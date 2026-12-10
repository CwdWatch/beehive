package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestDescriptorAtomicWriteDoesNotClobberConcurrentTempFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "worker.json")
	other := filepath.Join(dir, "worker.tmp-"+strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(other, []byte("other writer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkerDescriptorAtomic(target, []byte("descriptor"), false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(other)
	if err != nil || string(got) != "other writer" {
		t.Fatalf("other writer temp = %q, %v", got, err)
	}
}

func TestWriteFileAtomicConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "descriptor.json")
	if err := WriteFileAtomic(path, []byte(`{"value":"initial"}`)); err != nil {
		t.Fatal(err)
	}
	const writers = 12
	start, stop, readerDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	errs := make(chan error, writers+1)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			value := []byte(fmt.Sprintf(`{"writer":%d,"value":%q}`, i, strings.Repeat("x", i*1000)))
			for j := 0; j < 20; j++ {
				if err := WriteFileAtomic(path, value); err != nil {
					errs <- err
					return
				}
			}
		}(i)
	}
	go func() {
		defer close(readerDone)
		<-start
		for {
			select {
			case <-stop:
				return
			default:
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				errs <- err
				return
			}
			if !json.Valid(raw) {
				errs <- fmt.Errorf("invalid JSON in descriptor: %q", raw)
				return
			}
		}
	}()
	close(start)
	wg.Wait()
	close(stop)
	<-readerDone
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) {
		t.Fatalf("invalid final descriptor: %q", raw)
	}
}
