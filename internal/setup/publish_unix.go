//go:build !windows

package setup

import "os"

func protectStage(path string) error { return os.Chmod(path, 0700) }

func replaceConfig(source, destination, _ string) error { return os.Rename(source, destination) }
