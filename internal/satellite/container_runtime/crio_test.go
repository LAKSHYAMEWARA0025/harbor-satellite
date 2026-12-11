package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/require"
)

const testProxyEndpoint = "127.0.0.1:8585"

// runSetCrioConfig writes initial as registries.conf in a temp dir, runs
// setCrioConfigAt on it and returns the decoded result.
func runSetCrioConfig(t *testing.T, initial string, upstreams []string, runs int) map[string]any {
	t.Helper()

	dir := t.TempDir()
	confPath := filepath.Join(dir, "registries.conf")
	tempPath := filepath.Join(dir, "registries.toml")
	if initial != "" {
		require.NoError(t, os.WriteFile(confPath, []byte(initial), 0o600))
	}

	for range runs {
		_, err := setCrioConfigAt(confPath, tempPath, upstreams, testProxyEndpoint)
		require.NoError(t, err)
	}

	var got map[string]any
	_, err := toml.DecodeFile(confPath, &got)
	require.NoError(t, err)
	return got
}

func registryTables(t *testing.T, conf map[string]any) []map[string]any {
	t.Helper()

	registries, ok := conf["registry"].([]map[string]any)
	require.True(t, ok, "registry is %T", conf["registry"])
	return registries
}

func mirrorTables(t *testing.T, registry map[string]any) []map[string]any {
	t.Helper()

	mirrors, ok := registry["mirror"].([]map[string]any)
	require.True(t, ok, "mirror is %T", registry["mirror"])
	return mirrors
}

func TestSetCrioConfigKeepsExistingRegistrySettings(t *testing.T) {
	initial := `unqualified-search-registries = ["docker.io"]

[[registry]]
prefix = "docker.io"
location = "registry-1.docker.io"
blocked = true
insecure = true

[[registry.mirror]]
location = "mirror.corp:5000"
insecure = true
pull-from-mirror = "digest-only"
`

	tests := []struct {
		name      string
		upstreams []string
		// wantMirrors is the expected mirror locations of the existing registry.
		wantMirrors []string
		wantCount   int
	}{
		{
			name:        "mirror added to another registry",
			upstreams:   []string{"quay.io"},
			wantMirrors: []string{"mirror.corp:5000"},
			wantCount:   2,
		},
		{
			name:        "mirror added to the existing registry",
			upstreams:   []string{"registry-1.docker.io"},
			wantMirrors: []string{"mirror.corp:5000", testProxyEndpoint},
			wantCount:   1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conf := runSetCrioConfig(t, initial, test.upstreams, 1)

			require.Equal(t, []any{"docker.io"}, conf["unqualified-search-registries"])

			registries := registryTables(t, conf)
			require.Len(t, registries, test.wantCount)

			existing := registries[0]
			require.Equal(t, "docker.io", existing["prefix"])
			require.Equal(t, "registry-1.docker.io", existing["location"])
			require.Equal(t, true, existing["blocked"])
			require.Equal(t, true, existing["insecure"])

			mirrors := mirrorTables(t, existing)
			locations := make([]string, 0, len(mirrors))
			for _, mirror := range mirrors {
				location, ok := mirror["location"].(string)
				require.True(t, ok)
				locations = append(locations, location)
			}
			require.Equal(t, test.wantMirrors, locations)
			require.Equal(t, "digest-only", mirrors[0]["pull-from-mirror"])
			require.Equal(t, true, mirrors[0]["insecure"])
		})
	}
}

func TestSetCrioConfigAddsRegistry(t *testing.T) {
	tests := []struct {
		name    string
		initial string
	}{
		{name: "missing file"},
		{name: "file without registries", initial: "unqualified-search-registries = [\"docker.io\"]\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conf := runSetCrioConfig(t, test.initial, []string{"docker.io", "quay.io"}, 1)

			registries := registryTables(t, conf)
			require.Len(t, registries, 2)
			for i, upstream := range []string{"docker.io", "quay.io"} {
				require.Equal(t, upstream, registries[i]["location"])
				mirrors := mirrorTables(t, registries[i])
				require.Len(t, mirrors, 1)
				require.Equal(t, testProxyEndpoint, mirrors[0]["location"])
				require.Equal(t, true, mirrors[0]["insecure"])
			}
		})
	}
}

func TestSetCrioConfigDoesNotDuplicateMirror(t *testing.T) {
	conf := runSetCrioConfig(t, "", []string{"docker.io"}, 2)

	registries := registryTables(t, conf)
	require.Len(t, registries, 1)
	require.Len(t, mirrorTables(t, registries[0]), 1)
}
