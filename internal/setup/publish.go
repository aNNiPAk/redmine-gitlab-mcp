package setup

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

func publishSnapshot(path string, before snapshot, next []byte, load func(string) (snapshot, error)) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return fmt.Errorf("could not create the configuration directory")
	}
	staging, err := os.MkdirTemp(parent, ".redmine-gitlab-mcp-")
	if err != nil {
		return fmt.Errorf("could not open a private staging directory beside the configuration")
	}
	retain := false
	defer func() {
		if !retain {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := protectStage(staging); err != nil {
		return fmt.Errorf("could not secure staging directory")
	}
	mode := os.FileMode(0600)
	if before.info != nil {
		mode = before.info.Mode().Perm()
		if err := os.WriteFile(filepath.Join(staging, "previous"), before.data, 0600); err != nil {
			return fmt.Errorf("could not back up previous configuration")
		}
	}
	tmp := filepath.Join(staging, "next")
	if err := os.WriteFile(tmp, next, 0600); err != nil {
		return fmt.Errorf("could not stage updated configuration")
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return fmt.Errorf("could not preserve configuration mode")
	}
	current, err := load(path)
	if err != nil || (before.info == nil) != (current.info == nil) ||
		(before.info != nil && (!os.SameFile(before.info, current.info) ||
			before.info.Mode() != current.info.Mode() || !bytes.Equal(before.data, current.data))) {
		return fmt.Errorf("configuration changed since planning; retry with a fresh plan")
	}
	if current.info == nil {
		// Link publishes the file without replacing a path created concurrently.
		err = os.Link(tmp, path)
	} else {
		backup := filepath.Join(staging, "moved-original")
		err = replaceConfig(tmp, path, backup)
		if err != nil {
			// Windows can move the original before reporting replacement
			// failure. Never overwrite a file that appeared during recovery.
			if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
				_ = os.Link(backup, path)
			}
			restored, readErr := load(path)
			if readErr != nil || restored.info == nil || !bytes.Equal(restored.data, before.data) {
				retain = true
				return fmt.Errorf("could not restore configuration automatically; backup retained in %q", staging)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("could not publish updated configuration")
	}
	return nil
}
