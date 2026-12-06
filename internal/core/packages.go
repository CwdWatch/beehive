package core

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// PackagesOffline reports whether package-network operations are disabled.
func PackagesOffline() bool {
	v := strings.ToLower(os.Getenv("BEEHIVE_OFFLINE"))
	return v == "1" || v == "true" || v == "yes"
}
func DocsPath() string { return filepath.Join(PackageDir(), "docs") }
func GetBundledSkillsDir() string {
	packaged := filepath.Join(PackageDir(), "skills")
	if st, err := os.Stat(packaged); err == nil && st.IsDir() {
		return packaged
	}
	if root := sourceCheckoutRoot(); root != "" {
		dir := filepath.Join(root, "skills")
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	return packaged
}

func sourceCheckoutRoot() string {
	if root := os.Getenv("BEEHIVE_SOURCE_CHECKOUT"); root != "" {
		return root
	}
	// Release builds use -trimpath. Never resolve their module-relative paths
	// against the working directory; only an untrimmed source build knows its checkout.
	if _, filename, _, ok := runtime.Caller(0); ok && filepath.IsAbs(filename) {
		return filepath.Join(filepath.Dir(filename), "..", "..")
	}
	return ""
}
func TemporaryPackageDir(prefix string, suffix *string) string {
	s := ""
	if suffix != nil {
		s = *suffix
	}
	sum := sha256.Sum256([]byte(prefix + "-" + s))
	return filepath.Join(os.TempDir(), "beehive-extensions", prefix, fmt.Sprintf("%x", sum[:4]), s)
}
