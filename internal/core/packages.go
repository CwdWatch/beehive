package core

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PackagesOffline reports whether package-network operations are disabled.
func PackagesOffline() bool {
	v := strings.ToLower(os.Getenv("BEEHIVE_OFFLINE"))
	return v == "1" || v == "true" || v == "yes"
}
func DocsPath() string { return filepath.Join(PackageDir(), "docs") }
func GetBundledSkillsDir() string {
	p := filepath.Join(PackageDir(), "skills")
	if st, e := os.Stat(p); e == nil && st.IsDir() {
		return p
	}
	if root := os.Getenv("BEEHIVE_SOURCE_CHECKOUT"); root != "" {
		p = filepath.Join(root, "skills")
		if st, e := os.Stat(p); e == nil && st.IsDir() {
			return p
		}
	}
	return filepath.Join(PackageDir(), "skills")
}
func TemporaryPackageDir(prefix string, suffix *string) string {
	s := ""
	if suffix != nil {
		s = *suffix
	}
	sum := sha256.Sum256([]byte(prefix + "-" + s))
	return filepath.Join(os.TempDir(), "beehive-extensions", prefix, fmt.Sprintf("%x", sum[:4]), s)
}
