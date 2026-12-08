/*
Copyright 2026 The VolSync authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published
by the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package platform

import (
	"context"
	"fmt"

	"crypto/tls"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	ocpconfigv1 "github.com/openshift/api/config/v1"
	ocptls "github.com/openshift/controller-runtime-common/pkg/tls"
)

func getTLSProfile(ctx context.Context, k8sClient client.Client,
	logger logr.Logger) (*ocpconfigv1.TLSProfileSpec, error) {
	// Fetch the TLS profile from the APIServer resource.
	logger.Info("Cluster is OpenShift, querying API server for TLSProfiles")
	tlsSecurityProfileSpec, err := ocptls.FetchAPIServerTLSProfile(ctx, k8sClient)
	if err != nil {
		logger.Error(err, "unable to get TLS profile from API server")
		return nil, err
	}
	logger.Info("Using TLS profile",
		"minTLSVersion", tlsSecurityProfileSpec.MinTLSVersion,
		"ciphers", tlsSecurityProfileSpec.Ciphers)

	return &tlsSecurityProfileSpec, nil
}

func GetTLSProfileIfOpenShift(ctx context.Context, k8sClient client.Client,
	logger logr.Logger) (*ocpconfigv1.TLSProfileSpec, error) {
	p, err := GetProperties(ctx, k8sClient, logger)
	if err != nil {
		return nil, err
	}
	if !p.IsOpenShift {
		return nil, nil // Not OpenShift, nothing to do here
	}
	return p.TLSSecurityProfileSpec, nil
}

// StunnelGroupsFromTLSProfile passes OpenShift's IANA group names through to
// stunnel/OpenSSL. Do not use Go CurveID conversion here: mover image
// capabilities can differ from the operator's Go runtime.
func StunnelGroupsFromTLSProfile(groups []ocpconfigv1.TLSGroup) []string {
	mapped := make([]string, 0, len(groups))
	for _, group := range groups {
		mapped = append(mapped, string(group))
	}

	return mapped
}

func GetTLSConfigFromProfile(tlsSecurityProfileSpec ocpconfigv1.TLSProfileSpec, logger logr.Logger) func(*tls.Config) {
	// Create the TLS configuration function for the server endpoints.
	tlsConfig, unsupportedSettings := ocptls.NewTLSConfigFromProfile(tlsSecurityProfileSpec)
	if len(unsupportedSettings) > 0 {
		logger.Info("TLS configuration contains unsupported settings that will be ignored",
			"unsupportedSettings", unsupportedSettings)
	}

	return tlsConfig
}

// Setup TLS Security Profile Watcher to monitor for TLS profile changes.
// When the cluster's TLS profile changes, cancelFunc() will be called.
// This can be used to initiate shutdown of the operator to restart
// and pickup the changes.
func InitTLSSecurityProfileWatcherWithManager(mgr manager.Manager,
	initialTLSProfileSpec ocpconfigv1.TLSProfileSpec, logger logr.Logger, cancelFunc func()) error {
	tlsProfileWatcher := &ocptls.SecurityProfileWatcher{
		Client:                mgr.GetClient(),
		InitialTLSProfileSpec: initialTLSProfileSpec,
		OnProfileChange: func(_ context.Context, oldProfile, newProfile ocpconfigv1.TLSProfileSpec) {
			logger.Info("TLS security profile has changed, initiating graceful shutdown to reload configuration",
				"oldMinTLSVersion", oldProfile.MinTLSVersion,
				"newMinTLSVersion", newProfile.MinTLSVersion,
				"oldCiphers", oldProfile.Ciphers,
				"newCiphers", newProfile.Ciphers,
				"oldGroups", oldProfile.Groups,
				"newGroups", newProfile.Groups)
			// Cancel the context to trigger a graceful shutdown of the manager.
			// The operator will be restarted by the deployment controller.
			cancelFunc()
		},
	}

	return tlsProfileWatcher.SetupWithManager(mgr)
}

// Parse string version of ocpconfigv1.TLSProtocolVersion in format that others (such as stunnel) can interpret
// For our stunnel implementation (used by rsync-tls) we will use tlsv1.3 as the minimum
// unless something higher is picked (in future). No need to support older TLS versions
// as we're not allowing generic clients, only our rsync-tls client from replicationsource
func ParseTLSVersionForStunnelPSK(version ocpconfigv1.TLSProtocolVersion) (string, error) {
	switch version {
	case ocpconfigv1.VersionTLS10:
		fallthrough
	case ocpconfigv1.VersionTLS11:
		fallthrough
	case ocpconfigv1.VersionTLS12:
		fallthrough
	case ocpconfigv1.VersionTLS13:
		return "TLSv1.3", nil
	// Unfortunately this will need an update when new TLS versions become
	// available so we can convert to the format expected by openssl/stunnel
	default:
		return "", fmt.Errorf("unknown TLS version: %s", version)
	}
}
