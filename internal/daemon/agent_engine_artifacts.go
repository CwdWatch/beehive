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
	if rel, ok := artifactRelativePath(cwd, filePath); ok && logical != "" && !strings.HasPrefix(logical, ".") && !strings.HasPrefix(logical, "/") {
		ref["relativePath"] = rel
	}
	return ref
}

// LogicalArtifactPath retains synthetic names and cwd-relative paths; paths
// outside cwd are represented by their basename.
func LogicalArtifactPath(cwd, filePath string) string {
	if strings.HasPrefix(filePath, "<") && strings.HasSuffix(filePath, ">") {
		return filePath
	}
	if rel, ok := artifactRelativePath(cwd, filePath); ok && rel != "" && !strings.HasPrefix(rel, "..") && !strings.HasPrefix(rel, "/") {
		return rel
	}
	base := filepath.Base(filePath)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return "artifact"
	}
	return base
}

// artifactRelativePath compares lexical path components without resolving against
// the worker's process directory or collapsing parent components.
func artifactRelativePath(cwd, filePath string) (string, bool) {
	components := func(path string) []string {
		parts := strings.Split(filepath.ToSlash(path), "/")
		out := make([]string, 0, len(parts))
		if strings.HasPrefix(path, "/") {
			out = append(out, "")
		}
		for _, part := range parts {
			if part != "" && part != "." {
				out = append(out, part)
			}
		}
		return out
	}
	base, path := components(cwd), components(filePath)
	if len(base) > len(path) {
		return "", false
	}
	for i := range base {
		if base[i] != path[i] {
			return "", false
		}
	}
	return strings.ReplaceAll(strings.Join(path[len(base):], "/"), `\`, "/"), true
}

// NowMillis returns Unix epoch milliseconds, or zero for a pre-epoch clock.
func NowMillis() uint64 {
	n := time.Now().UnixMilli()
	if n < 0 {
		return 0
	}
	return uint64(n)
}
