package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

const MaxLocalCatalogBytes int64 = 256 * 1024
const MaxLocalCatalogEntries = 50
const localCatalogReadChunk = 64 * 1024

type LocalCatalogLoadResult struct {
	Entries []McpServiceEntry
	Path    *string
}
type localCatalogFile struct {
	Version uint8             `json:"version"`
	Entries []McpServiceEntry `json:"entries"`
}

func LoadLocalServiceCatalog(path string, reserved map[string]string) (LocalCatalogLoadResult, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return LocalCatalogLoadResult{}, nil
	}
	if err != nil {
		return LocalCatalogLoadResult{}, nil
	}
	if !info.Mode().IsRegular() {
		return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s is not a regular file; directories, FIFOs and devices are refused", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s could not be read", path)
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	data := make([]byte, 0)
	chunk := make([]byte, localCatalogReadChunk)
	for {
		n, e := reader.Read(chunk)
		if n > 0 {
			data = append(data, chunk[:n]...)
			if int64(len(data)) > MaxLocalCatalogBytes {
				return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s exceeds the maximum of %d bytes", path, MaxLocalCatalogBytes)
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s could not be read", path)
		}
	}
	var doc localCatalogFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&doc) != nil || doc.Entries == nil || decoder.Decode(new(any)) != io.EOF {
		return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s is not valid JSON", path)
	}
	if doc.Version != 1 {
		return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s has an unsupported version; expected 1", path)
	}
	if len(doc.Entries) > MaxLocalCatalogEntries {
		return LocalCatalogLoadResult{}, fmt.Errorf("Local service source %s has %d entries; the maximum is %d", path, len(doc.Entries), MaxLocalCatalogEntries)
	}
	seen := map[string]bool{}
	for i, e := range doc.Entries {
		at := fmt.Sprintf("Local service source %s, entry %d", path, i)
		if err := e.Validate(); err != nil {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s: %v", at, err)
		}
		id := e.Server
		for _, p := range e.Provenance {
			if p.Source != ProvenanceSource("user") {
				return LocalCatalogLoadResult{}, fmt.Errorf("%s (%s): local entries may only carry provenance source \"user\"", at, id)
			}
		}
		if len(e.Provenance) == 0 {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s (%s): local entries need at least one provenance record with source \"user\"", at, id)
		}
		if e.LegacyBuiltin {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s (%s): local entries cannot claim legacyBuiltin; it is reserved for Beehive built-ins", at, id)
		}
		if e.Verification.Status != VerificationStatus("unverified") {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s (%s): local entries cannot claim review status", at, id)
		}
		if e.Setup.Readiness != nil {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s (%s): local entries cannot claim setup.readiness; readiness is a Beehive audit assessment", at, id)
		}
		if seen[id] {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s: duplicate local id %q", at, id)
		}
		seen[id] = true
		if label, ok := reserved[id]; ok {
			return LocalCatalogLoadResult{}, fmt.Errorf("%s: id %q collides with the bundled catalog entry for %q; local sources cannot shadow or rebind built-ins — pick another id", at, id, label)
		}
	}
	return LocalCatalogLoadResult{Entries: doc.Entries, Path: &path}, nil
}
