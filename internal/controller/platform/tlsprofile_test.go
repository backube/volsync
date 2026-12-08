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
	"crypto/tls"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/go-logr/logr"
	ocpconfigv1 "github.com/openshift/api/config/v1"
)

const testCipher = "ECDHE-RSA-AES128-GCM-SHA256"

var _ = Describe("Test tlsprofile helper funcs", func() {
	Describe("StunnelGroupsFromTLSProfile", func() {
		It("passes group names through unchanged", func() {
			groups := []ocpconfigv1.TLSGroup{"TestGroup", "FutureTestGroup"}

			Expect(StunnelGroupsFromTLSProfile(groups)).
				To(Equal([]string{"TestGroup", "FutureTestGroup"}))
		})
	})

	Describe("TLS profile config", func() {
		It("should restrict curve preferences to the groups in the TLS profile", func() {
			profile := ocpconfigv1.TLSProfileSpec{
				MinTLSVersion: ocpconfigv1.VersionTLS12,
				Ciphers:       []string{testCipher},
				Groups:        []ocpconfigv1.TLSGroup{ocpconfigv1.TLSGroupX25519},
			}

			config := &tls.Config{}
			GetTLSConfigFromProfile(profile, logr.Discard())(config)

			Expect(config.MinVersion).To(Equal(uint16(tls.VersionTLS12)))
			Expect(config.CurvePreferences).To(Equal([]tls.CurveID{tls.X25519}))
		})

		It("should leave TLS library defaults unchanged when the profile has no groups", func() {
			profile := ocpconfigv1.TLSProfileSpec{
				MinTLSVersion: ocpconfigv1.VersionTLS12,
				Ciphers:       []string{testCipher},
			}
			config := &tls.Config{}

			GetTLSConfigFromProfile(profile, logr.Discard())(config)

			Expect(config.CurvePreferences).To(BeNil())
		})

		It("should leave TLS library defaults unchanged when all profile groups are unsupported", func() {
			profile := ocpconfigv1.TLSProfileSpec{
				MinTLSVersion: ocpconfigv1.VersionTLS12,
				Ciphers:       []string{testCipher},
				Groups:        []ocpconfigv1.TLSGroup{"UnsupportedGroup"},
			}
			config := &tls.Config{}

			GetTLSConfigFromProfile(profile, logr.Discard())(config)

			Expect(config.CurvePreferences).To(BeNil())
		})
	})

	Describe("ParseTLSVersionForStunnelPSK - should use TLS 1.3", func() {
		It("Should convert the golang TLS version string into one sTunnel/openssl can use", func() {
			tlsVersion, err := ParseTLSVersionForStunnelPSK(ocpconfigv1.VersionTLS10)
			Expect(err).NotTo(HaveOccurred())
			Expect(tlsVersion).To(Equal("TLSv1.3"))

			tlsVersion, err = ParseTLSVersionForStunnelPSK(ocpconfigv1.VersionTLS11)
			Expect(err).NotTo(HaveOccurred())
			Expect(tlsVersion).To(Equal("TLSv1.3"))

			tlsVersion, err = ParseTLSVersionForStunnelPSK(ocpconfigv1.VersionTLS12)
			Expect(err).NotTo(HaveOccurred())
			Expect(tlsVersion).To(Equal("TLSv1.3"))

			tlsVersion, err = ParseTLSVersionForStunnelPSK(ocpconfigv1.VersionTLS13)
			Expect(err).NotTo(HaveOccurred())
			Expect(tlsVersion).To(Equal("TLSv1.3"))

			// Unknown version
			var fakeVersion ocpconfigv1.TLSProtocolVersion = "VersionNotExisting"
			tlsVersion, err = ParseTLSVersionForStunnelPSK(fakeVersion)
			Expect(err).To(HaveOccurred())
			Expect(tlsVersion).To(Equal(""))
		})
	})
})
