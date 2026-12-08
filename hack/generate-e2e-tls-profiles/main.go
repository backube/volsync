package main

import (
	"fmt"
	"os"
	"sort"

	configv1 "github.com/openshift/api/config/v1"
	"gopkg.in/yaml.v3"
)

type tlsProfile struct {
	Name   string   `yaml:"name"`
	Groups []string `yaml:"groups"`
}

func main() {
	profileTypes := make([]configv1.TLSProfileType, 0, len(configv1.TLSProfiles))
	// Iterate over all built-in OpenShift TLS profiles, excluding the "Custom" profile type.
	// This will potentially generate new TLS profiles in the future, so we want to ensure
	// that we include all of them.
	for profileType := range configv1.TLSProfiles {
		if profileType != configv1.TLSProfileCustomType {
			profileTypes = append(profileTypes, profileType)
		}
	}
	sort.Slice(profileTypes, func(i, j int) bool {
		return profileTypes[i] < profileTypes[j]
	})

	profiles := make([]tlsProfile, 0, len(profileTypes))
	for _, profileType := range profileTypes {
		profile, ok := configv1.TLSProfiles[profileType]
		if !ok || profile == nil || len(profile.Groups) == 0 {
			fmt.Fprintf(os.Stderr, "built-in OpenShift TLS profile %q has no Groups definition\n", profileType)
			os.Exit(1)
		}

		groups := make([]string, 0, len(profile.Groups))
		for _, group := range profile.Groups {
			groups = append(groups, string(group))
		}
		profiles = append(profiles, tlsProfile{Name: string(profileType), Groups: groups})
	}

	// yamllint (document-start rule) requires the generated file to begin
	// with an explicit YAML document start marker.
	if _, err := fmt.Fprintln(os.Stdout, "---"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	encoder := yaml.NewEncoder(os.Stdout)
	encoder.SetIndent(2)
	if err := encoder.Encode(struct {
		TLSProfiles []tlsProfile `yaml:"tls_profiles"`
	}{TLSProfiles: profiles}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := encoder.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
