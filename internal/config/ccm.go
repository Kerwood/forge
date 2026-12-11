package config

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// The Talos cloud controller manager is released for each Talos minor
// version, as v1.<minor>.<patch>, though not for every minor. Its manifest is
// in the release's tag.

// ccmBase is the repository the manifests are read from, a variable for tests.
var ccmBase = "https://raw.githubusercontent.com/siderolabs/talos-cloud-controller-manager"

func ccmURL(tag string) string {
	return ccmBase + "/" + tag + "/docs/deploy/cloud-controller-manager.yml"
}

// ResolveCCMManifest checks talos.ccmManifest, or sets it to the newest CCM
// release for the Talos minor version when it is empty. A Talos upgrade then
// brings its CCM along, and a missing release stops Forge at startup, rather
// than a cluster at creation.
func (c *Config) ResolveCCMManifest(ctx context.Context, client *http.Client) error {
	if c.Talos.CCMManifest != "" {
		ok, err := exists(ctx, client, c.Talos.CCMManifest)
		if err != nil {
			return fmt.Errorf("checking talos.ccmManifest: %w", err)
		}
		if !ok {
			return fmt.Errorf("talos.ccmManifest: %s doesn't exist", c.Talos.CCMManifest)
		}
		return nil
	}
	m := versionRe.FindStringSubmatch(c.Talos.Version)
	if m == nil {
		return fmt.Errorf("talos.version %q isn't a version like v1.14.7", c.Talos.Version)
	}
	minor, _ := strconv.Atoi(m[1])
	found := ""
	// Patch releases are few, so the newest is found by counting up.
	for patch := 0; patch < 20; patch++ {
		u := ccmURL(fmt.Sprintf("v1.%d.%d", minor, patch))
		ok, err := exists(ctx, client, u)
		if err != nil {
			return fmt.Errorf("looking for the Talos cloud controller manager for Talos %s: %w", c.Talos.Version, err)
		}
		if !ok {
			break
		}
		found = u
	}
	if found == "" {
		return fmt.Errorf("the Talos cloud controller manager has no v1.%d release for Talos %s yet, set talos.ccmManifest to the manifest of another release", minor, c.Talos.Version)
	}
	c.Talos.CCMManifest = found
	return nil
}

// exists reports whether a URL answers 200, or false on 404.
func exists(ctx context.Context, client *http.Client, url string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("%s answered %s", url, resp.Status)
	}
}
