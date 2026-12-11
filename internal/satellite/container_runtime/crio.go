package runtime

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/viper"
)

const (
	tempRegistriesConfigPath = "/etc/containers/registries.toml"
	registriesConfigPath     = "/etc/containers/registries.conf"
)

func setCrioConfig(upstreamRegistries []string, proxyEndpoint string) (string, error) {
	return setCrioConfigAt(registriesConfigPath, tempRegistriesConfigPath, upstreamRegistries, proxyEndpoint)
}

// setCrioConfigAt adds the proxy endpoint as a mirror of the upstream registries
// in the registries.conf at confPath. tempPath is a scratch .toml copy of it.
func setCrioConfigAt(confPath, tempPath string, upstreamRegistries []string, proxyEndpoint string) (string, error) {
	if _, err := os.Stat(confPath); os.IsNotExist(err) {
		f, err := os.Create(filepath.Clean(confPath))
		if err != nil {
			return "", fmt.Errorf("error creating registries.conf: %w", err)
		}
		_ = f.Close()
	}

	bkPath, err := backupFile(confPath)
	if err != nil {
		return "", fmt.Errorf("failed to backup registries.conf: %w", err)
	}

	// viper fails to recognise .conf file extension, so copy into a temporary .toml file
	if err := copyFile(confPath, tempPath); err != nil {
		return bkPath, fmt.Errorf("failed to copy registries.conf file to temporary .toml file: %w", err)
	}

	v := viper.New()
	v.SetConfigFile(tempPath)
	v.SetConfigType("toml")

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return bkPath, fmt.Errorf("failed to read registries.conf: %w", err)
		}
	}

	registries, err := tomlTables(v.Get("registry"))
	if err != nil {
		return bkPath, fmt.Errorf("failed to read registries.conf: registry: %w", err)
	}

	insecure := !strings.HasPrefix(proxyEndpoint, "https://")

	registries, err = addCrioMirror(registries, upstreamRegistries, proxyEndpoint, insecure)
	if err != nil {
		return bkPath, fmt.Errorf("failed to read registries.conf: %w", err)
	}

	v.Set("registry", registries)

	if err := v.WriteConfigAs(tempPath); err != nil {
		return bkPath, fmt.Errorf("failed to write registries.conf: %w", err)
	}

	// validate TOML before committing
	data, err := os.ReadFile(filepath.Clean(tempPath))
	if err != nil {
		return bkPath, fmt.Errorf("failed to read temp registries file: %w", err)
	}
	if err := validateTOML(data); err != nil {
		if bkPath != "" {
			if restoreErr := restoreBackup(bkPath, confPath); restoreErr != nil {
				return bkPath, fmt.Errorf("registries.conf validation failed and rollback failed: %w", restoreErr)
			}
		}
		return bkPath, fmt.Errorf("registries.conf validation failed, rolled back: %w", err)
	}

	// copy contents of temp file back into actual path
	if err := copyFile(tempPath, confPath); err != nil {
		return bkPath, fmt.Errorf("failed to copy temporary .toml file to registries.conf: %w", err)
	}

	// cleanup: delete temporary file (non-fatal)
	_ = os.Remove(tempPath)

	return bkPath, nil
}

// addCrioMirror adds the proxy endpoint as a mirror of every upstream registry.
// The [[registry]] tables are edited as plain maps, so settings this code does
// not know about (prefix, blocked, insecure, pull-from-mirror, ...) are kept.
func addCrioMirror(registries []map[string]any, upstreamRegistries []string, proxyEndpoint string, insecure bool) ([]map[string]any, error) {
	for _, upstream := range upstreamRegistries {
		mirror := map[string]any{"location": proxyEndpoint, "insecure": insecure}

		idx := slices.IndexFunc(registries, func(r map[string]any) bool {
			return r["location"] == upstream
		})
		if idx < 0 {
			registries = append(registries, map[string]any{
				"location": upstream,
				"mirror":   []map[string]any{mirror},
			})
			continue
		}

		mirrors, err := tomlTables(registries[idx]["mirror"])
		if err != nil {
			return nil, fmt.Errorf("registry %q: mirror: %w", upstream, err)
		}
		hasMirror := slices.ContainsFunc(mirrors, func(m map[string]any) bool {
			return m["location"] == proxyEndpoint
		})
		if !hasMirror {
			mirrors = append(mirrors, mirror)
		}
		registries[idx]["mirror"] = mirrors
	}
	return registries, nil
}

// tomlTables returns a decoded TOML array of tables as a slice of maps.
// A missing value is an empty slice.
func tomlTables(value any) ([]map[string]any, error) {
	switch tables := value.(type) {
	case nil:
		return nil, nil
	case []map[string]any:
		return tables, nil
	case []any:
		result := make([]map[string]any, 0, len(tables))
		for _, table := range tables {
			m, ok := table.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("expected a table, got %T", table)
			}
			result = append(result, m)
		}
		return result, nil
	default:
		return nil, fmt.Errorf("expected an array of tables, got %T", value)
	}
}

// copyFile copies a file from src to dst, replacing dst if it exists.
func copyFile(src, dst string) error {
	in, err := os.Open(filepath.Clean(src))
	if err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
	}()

	out, err := os.Create(filepath.Clean(dst))
	if err != nil {
		return err
	}
	defer func() {
		_ = out.Close()
	}()

	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
