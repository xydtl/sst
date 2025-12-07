package project

import (
	"log/slog"
	"strings"

	"github.com/Masterminds/semver/v3"
)

type ProjectPreflight struct{}

func (p *Project) getProvidersUpgrading(workdir *PulumiWorkdir) map[string]string {
	log := slog.Default().With("service", "project.preflight")
	result := make(map[string]string)
	checkpoint, err := workdir.Export()

	if err != nil || checkpoint == nil || checkpoint.Latest == nil {
		return result
	}

	// looking at provider resources (type = "pulumi:providers:*")
	providerVersions := make(map[string]string) // URN -> version
	for _, resource := range checkpoint.Latest.Resources {
		resourceType := string(resource.Type)
		if !strings.HasPrefix(resourceType, "pulumi:providers:") {
			continue
		}

		if resource.Inputs == nil {
			continue
		}

		versionInterface, ok := resource.Inputs["version"]
		if !ok {
			continue
		}

		version, ok := versionInterface.(string)
		if !ok {
			continue
		}

		providerVersions[string(resource.URN)] = version
	}

	// Track which providers are actually used by resources
	providersInUse := make(map[string]string) // provider name -> version

	for _, resource := range checkpoint.Latest.Resources {
		if resource.Provider == "" {
			continue
		}

		// The provider field has a UUID at the end that we need to strip
		// Resource provider:  "urn:pulumi:james::aws-full::pulumi:providers:random::default_4_18_2::61adb215-aad5-4981-a591-ef3b50cb5dcc"
		// Provider URN:       "urn:pulumi:james::aws-full::pulumi:providers:random::default_4_18_2"
		// We need to strip the last "::" and UUID
		providerRef := string(resource.Provider)
		providerRefParts := strings.Split(providerRef, "::")
		if len(providerRefParts) < 4 {
			continue
		}
		// Remove the UUID (last part) to get the provider URN
		providerURN := strings.Join(providerRefParts[:len(providerRefParts)-1], "::")

		// Look up the provider version from the map we built
		version, ok := providerVersions[providerURN]
		if !ok {
			continue
		}

		// Extract provider type from the URN (e.g., "pulumi:providers:aws")
		if len(providerRefParts) < 3 {
			continue
		}
		providerType := providerRefParts[2]
		if !strings.HasPrefix(providerType, "pulumi:providers:") {
			continue
		}

		providerName := strings.TrimPrefix(providerType, "pulumi:providers:")

		// Track provider usage - handle multiple versions
		if _, ok := providersInUse[providerName]; !ok {
			providersInUse[providerName] = version
		}
	}

	// Step 3: Compare versions in state with lock file
	for _, lockEntry := range p.lock {
		currProviderVersion, exists := providersInUse[lockEntry.Name]
		if !exists {
			continue
		}

		// Check each version in use for this provider
		log.Info("comparing versions",
			"provider", lockEntry.Name,
			"state", currProviderVersion,
			"lock", lockEntry.Version)

		stateVer, err := semver.NewVersion(currProviderVersion)
		lockVer, err2 := semver.NewVersion(lockEntry.Version)

		if err == nil && err2 == nil {
			upgradeType := ""
			if stateVer.Major() < lockVer.Major() {
				upgradeType = "major"
				log.Warn("major provider version upgrade detected",
					"provider", lockEntry.Name,
					"state_version", currProviderVersion,
					"lock_version", lockEntry.Version,
					"state_major", stateVer.Major(),
					"lock_major", lockVer.Major())
			} else if stateVer.Minor() < lockVer.Minor() {
				upgradeType = "minor"
				log.Info("minor provider version upgrade detected",
					"provider", lockEntry.Name,
					"state_version", currProviderVersion,
					"lock_version", lockEntry.Version)
			} else if stateVer.Patch() < lockVer.Patch() {
				upgradeType = "patch"
				log.Info("patch provider version upgrade detected",
					"provider", lockEntry.Name,
					"state_version", currProviderVersion,
					"lock_version", lockEntry.Version)
			}

			if upgradeType != "" {
				if existing, ok := result[lockEntry.Name]; ok {
					if existing == "major" {
						continue
					} else if existing == "minor" && upgradeType == "patch" {
						continue
					}
				}
				result[lockEntry.Name] = upgradeType
			}
		}
	}

	return result
}
