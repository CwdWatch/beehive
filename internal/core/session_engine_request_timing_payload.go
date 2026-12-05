package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

const RequestPayloadCaptureKeep = 64
const RequestPayloadBudgetBytes = 64 * 1024 * 1024
const requestPayloadWriteQueueCapacity = RequestPayloadCaptureKeep

type RequestPayloadCapture struct {
	root string
	dir  string
	keep int
}

type requestCaptureJob struct {
	root       string
	dir        string
	keep       int
	payload    json.RawMessage
	model      agent.Model
	sessionID  *string
	requestSeq uint64
	nowMS      int64
	captureSeq uint64
	estimate   uint64
}

type requestCaptureWriter struct {
	jobs     chan requestCaptureJob
	queued   atomic.Uint64
	retained atomic.Uint64
}

var requestCaptureSequence atomic.Uint64
var requestCaptureWriterOnce sync.Once
var sharedRequestCaptureWriter *requestCaptureWriter

func NewRequestPayloadCapture(agentDir string) RequestPayloadCapture {
	return RequestPayloadCapture{root: agentDir, dir: filepath.Join(agentDir, "logs", "request-payloads"), keep: RequestPayloadCaptureKeep}
}

func RequestPayloadCaptureAtRooted(root, dir string, keep int) RequestPayloadCapture {
	return RequestPayloadCapture{root: root, dir: dir, keep: keep}
}

func (c RequestPayloadCapture) Record(payload any, model agent.Model, sessionID *string, requestSeq uint64) {
	if runtime.GOOS == "windows" {
		return
	}
	writer := getRequestCaptureWriter()
	if !writer.reserveQueueSlot() {
		return
	}
	estimate := requestPayloadEstimate(payload)
	if !writer.reservePayloadBytes(estimate) {
		writer.queued.Add(^uint64(0))
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		writer.queued.Add(^uint64(0))
		writer.retained.Add(^uint64(estimate - 1))
		return
	}
	encodedEstimate := uint64(len(encoded))
	if encodedEstimate > ^uint64(0)/3 {
		encodedEstimate = ^uint64(0)
	} else {
		encodedEstimate *= 3
	}
	if encodedEstimate > estimate {
		difference := encodedEstimate - estimate
		if !writer.reservePayloadBytes(difference) {
			writer.queued.Add(^uint64(0))
			writer.retained.Add(^uint64(estimate - 1))
			return
		}
		estimate = encodedEstimate
	}
	var session *string
	if sessionID != nil {
		value := *sessionID
		session = &value
	}
	job := requestCaptureJob{
		root: c.root, dir: c.dir, keep: c.keep, payload: append(json.RawMessage(nil), encoded...),
		model: model, sessionID: session, requestSeq: requestSeq, nowMS: time.Now().UnixMilli(),
		captureSeq: requestCaptureSequence.Add(1), estimate: estimate,
	}
	select {
	case writer.jobs <- job:
	default:
		writer.queued.Add(^uint64(0))
		writer.retained.Add(^uint64(estimate - 1))
	}
}

func getRequestCaptureWriter() *requestCaptureWriter {
	requestCaptureWriterOnce.Do(func() {
		writer := &requestCaptureWriter{jobs: make(chan requestCaptureJob, requestPayloadWriteQueueCapacity)}
		sharedRequestCaptureWriter = writer
		go writer.drain()
	})
	return sharedRequestCaptureWriter
}

func (w *requestCaptureWriter) reserveQueueSlot() bool {
	for {
		queued := w.queued.Load()
		if queued >= requestPayloadWriteQueueCapacity {
			return false
		}
		if w.queued.CompareAndSwap(queued, queued+1) {
			return true
		}
	}
}

func (w *requestCaptureWriter) reservePayloadBytes(estimate uint64) bool {
	for {
		retained := w.retained.Load()
		if estimate > RequestPayloadBudgetBytes || retained > RequestPayloadBudgetBytes-estimate {
			return false
		}
		if w.retained.CompareAndSwap(retained, retained+estimate) {
			return true
		}
	}
}

func (w *requestCaptureWriter) drain() {
	for job := range w.jobs {
		w.queued.Add(^uint64(0))
		_ = writeRequestCapture(job)
		w.retained.Add(^uint64(job.estimate - 1))
	}
}

func requestPayloadEstimate(payload any) uint64 {
	const nodeBytes uint64 = 32
	var tree func(reflect.Value) uint64
	add := func(left, right uint64) uint64 {
		if ^uint64(0)-left < right {
			return ^uint64(0)
		}
		return left + right
	}
	tree = func(value reflect.Value) uint64 {
		if !value.IsValid() {
			return nodeBytes
		}
		switch value.Kind() {
		case reflect.Interface, reflect.Pointer:
			if value.IsNil() {
				return nodeBytes
			}
			return tree(value.Elem())
		case reflect.String:
			return add(nodeBytes, uint64(value.Len()))
		case reflect.Array, reflect.Slice:
			if value.IsNil() {
				return nodeBytes
			}
			total := nodeBytes
			for i := 0; i < value.Len(); i++ {
				total = add(total, add(nodeBytes, tree(value.Index(i))))
			}
			return total
		case reflect.Map:
			if value.IsNil() {
				return nodeBytes
			}
			total := nodeBytes
			iter := value.MapRange()
			for iter.Next() {
				keyBytes := uint64(0)
				if iter.Key().Kind() == reflect.String {
					keyBytes = uint64(iter.Key().Len())
				}
				entry := add(keyBytes, add(tree(iter.Value()), nodeBytes+64))
				total = add(total, entry)
			}
			return total
		case reflect.Struct:
			total := nodeBytes
			for i := 0; i < value.NumField(); i++ {
				field := value.Type().Field(i)
				if !field.IsExported() || field.Tag.Get("json") == "-" {
					continue
				}
				total = add(total, add(uint64(len(field.Name))+nodeBytes, tree(value.Field(i))))
			}
			return total
		default:
			return nodeBytes
		}
	}
	bytes := tree(reflect.ValueOf(payload))
	if bytes > ^uint64(0)/3 {
		return ^uint64(0)
	}
	return bytes * 3
}

func writeRequestCapture(job requestCaptureJob) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if err := refuseRequestCaptureSymlinks(job.root, job.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(job.dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(job.dir, 0700); err != nil {
		return err
	}
	envelope := map[string]any{
		"ts": time.UnixMilli(job.nowMS).UTC().Format(time.RFC3339Nano), "model": job.model.ID,
		"requestSeq": job.requestSeq, "payload": job.payload,
	}
	if job.sessionID != nil {
		envelope["sessionId"] = *job.sessionID
	}
	if job.model.Provider != "" {
		envelope["provider"] = job.model.Provider
	}
	if job.model.API != "" {
		envelope["api"] = job.model.API
	}
	if requestBytes := measureRequestBytes(job.payload); requestBytes != nil {
		envelope["requestBytes"] = *requestBytes
	}
	body, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%d-%d-%08d.json", job.nowMS, os.Getpid(), job.captureSeq)
	target := filepath.Join(job.dir, name)
	temp := target + ".tmp"
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(body)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = os.Chmod(temp, 0600)
	}
	if writeErr == nil {
		writeErr = os.Rename(temp, target)
	}
	if writeErr != nil {
		_ = os.Remove(temp)
		return writeErr
	}
	pruneRequestCaptures(job.dir, job.keep)
	return nil
}

func refuseRequestCaptureSymlinks(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("%s: capture directory is outside trust root", dir)
	}
	if rel == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: refusing payload capture through symlink", current)
		}
	}
	return nil
}

func pruneRequestCaptures(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		extension := strings.TrimPrefix(filepath.Ext(entry.Name()), ".")
		if strings.EqualFold(extension, "json") || strings.EqualFold(extension, "tmp") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	if keep < 0 {
		keep = 0
	}
	for _, name := range names[:max(0, len(names)-keep)] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}
