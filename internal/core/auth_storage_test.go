package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFileAuthStorageBackendRoundTripAndReadCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	backend := NewFileAuthStorageBackend(path)
	first, err := backend.Read()
	if err != nil || first == nil || *first != "{}" {
		t.Fatalf("initial read = %v, %v", first, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0600 {
			t.Fatalf("mode = %04o", got)
		}
	}
	if _, err = os.Stat(LockPathFor(path)); !os.IsNotExist(err) {
		t.Fatalf("first read left lock: %v", err)
	}
	second, err := backend.Read()
	if err != nil || second == nil || *second != "{}" {
		t.Fatalf("cached read = %v, %v", second, err)
	}
	if _, err = os.Stat(LockPathFor(path)); !os.IsNotExist(err) {
		t.Fatalf("cached read acquired a lock: %v", err)
	}
}

func TestFileAuthStorageBackendObservesAtomicReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	backend := NewFileAuthStorageBackend(path)
	if _, err := backend.Read(); err != nil {
		t.Fatal(err)
	}
	if err := backend.WithLock(func(current *string) (*string, error) {
		if current == nil || *current != "{}" {
			t.Fatalf("current = %v", current)
		}
		next := `{"saved":"credential"}`
		return &next, nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err := backend.Read()
	if err != nil || got == nil || *got != `{"saved":"credential"}` {
		t.Fatalf("read after write = %v, %v", got, err)
	}
}

func TestFileAuthStorageBackendRejectsInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte{'{', '"', 0xff, '"', ':', '1', '}'}, 0600); err != nil {
		t.Fatal(err)
	}
	backend := NewFileAuthStorageBackend(path)
	if _, err := backend.Read(); err == nil {
		t.Fatal("Read accepted invalid UTF-8")
	}
	called := false
	if err := backend.WithLock(func(*string) (*string, error) {
		called = true
		return nil, nil
	}); err == nil || called {
		t.Fatalf("WithLock error = %v, callback called = %v", err, called)
	}
}

func TestInMemoryAuthStorageBackendReadModifyWrite(t *testing.T) {
	backend := &InMemoryAuthStorageBackend{}
	if err := backend.WithLock(func(current *string) (*string, error) {
		if current != nil {
			t.Fatalf("initial value = %q", *current)
		}
		next := "{}"
		return &next, nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err := backend.Read()
	if err != nil || got == nil || *got != "{}" {
		t.Fatalf("read = %v, %v", got, err)
	}
}

func TestParseStorageDataNormalizesNestedDuplicateKeys(t *testing.T) {
	content := `{"provider":{"type":"api_key","key":"old","extra":{"b":1,"a":2,"b":3},"key":"new"}}`
	data, err := ParseStorageData(&content)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"provider":{"type":"api_key","key":"new","extra":{"b":3,"a":2}}}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestParseStorageDataDuplicateNumbers(t *testing.T) {
	for _, input := range []string{
		`{"first":1e400,"middle":0,"first":1}`,
		`{"provider":{"first":1e400,"middle":0,"first":1}}`,
		`{"first":1,"middle":0,"first":1e400}`,
		`{"provider":{"first":1,"middle":0,"first":1e400}}`,
	} {
		if _, err := ParseStorageData(&input); err == nil {
			t.Errorf("accepted out-of-range number in %s", input)
		}
	}
	input := `{"first":{"a":1,"b":2,"a":3},"middle":0,"first":{"x":1,"y":2,"x":4}}`
	data, err := ParseStorageData(&input)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"first":{"x":4,"y":2},"middle":0}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestAuthStorageSaveCanonicalizesUnknownStringsAndKeepsOrder(t *testing.T) {
	content := `{"other":{"text":"\u0061","items":["\u0062"]},"provider":{"type":"oauth","access":"old","refresh":null,"expires":1}}`
	backend := &InMemoryAuthStorageBackend{value: &content}
	storage := NewAuthStorage(backend, NoOAuth{})
	storage.Set("provider", AuthCredential{Type: "oauth", Access: "new", Expires: 2})
	got, err := backend.Read()
	if err != nil || got == nil {
		t.Fatalf("read = %v, %v", got, err)
	}
	want := `{
  "other": {
    "text": "a",
    "items": [
      "b"
    ]
  },
  "provider": {
    "type": "oauth",
    "access": "new",
    "refresh": null,
    "expires": 2
  }
}`
	if *got != want {
		t.Fatalf("got %s, want %s", *got, want)
	}
}

func TestParseStorageDataRejectsInvalidUnicode(t *testing.T) {
	content := `{"provider":"\ud800"}`
	if _, err := ParseStorageData(&content); err == nil {
		t.Fatal("accepted an unpaired Unicode surrogate")
	}
	for _, valid := range []string{`{"provider":"\ud83d\ude00"}`, `{"provider":"\\ud800"}`} {
		if _, err := ParseStorageData(&valid); err != nil {
			t.Fatalf("rejected valid JSON %q: %v", valid, err)
		}
	}
}
