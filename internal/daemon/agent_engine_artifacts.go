package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"
)

// ArtifactReference creates the stable public reference for a session artifact.
func ArtifactReference(sessionID, cwd, artifactType, filePath string) map[string]string {
	if filePath == "" {
		return nil
	}
	digest := sha256.Sum256([]byte(sessionID + "\x00" + artifactType + "\x00" + filePath))
	logical := LogicalArtifactPath(cwd, filePath)
	ref := map[string]string{"id": "artifact_" + hex.EncodeToString(digest[:])[:16], "sessionId": sessionID, "type": artifactType, "logicalPath": logical}
	absCwd, cwdErr := filepath.Abs(cwd)
	absFile, fileErr := filepath.Abs(filePath)
	if cwdErr == nil && fileErr == nil {
		if rel, err := filepath.Rel(absCwd, absFile); err == nil && logical != "" && !strings.HasPrefix(logical, ".") && !filepath.IsAbs(logical) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			ref["relativePath"] = filepath.ToSlash(rel)
		}
	}
	return ref
}

// LogicalArtifactPath retains synthetic names and cwd-relative paths; paths
// outside cwd are represented by their basename.
func LogicalArtifactPath(cwd, filePath string) string {
	if strings.HasPrefix(filePath, "<") && strings.HasSuffix(filePath, ">") {
		return filePath
	}
	absCwd, cwdErr := filepath.Abs(cwd)
	absFile, fileErr := filepath.Abs(filePath)
	if cwdErr == nil && fileErr == nil {
		if rel, err := filepath.Rel(absCwd, absFile); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel)
		}
	}
	base := filepath.Base(filePath)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return "artifact"
	}
	return base
}

// NowMillis returns Unix epoch milliseconds, or zero for a pre-epoch clock.
func NowMillis() uint64 {
	n := time.Now().UnixMilli()
	if n < 0 {
		return 0
	}
	return uint64(n)
}
