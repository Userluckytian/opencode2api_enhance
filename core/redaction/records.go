package redaction

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Service names written into records so the page can tell where a request
// came from. Any module may pass its own service label in RequestMeta.
const (
	ServiceProvider = "provider"
	ServiceFreeTier = "free-tier"
)

// Retention mirrors magpie's records page: 30 days and 100 MiB in all.
const (
	RecordKeepDays  = 30
	RecordKeepBytes = int64(100 << 20)
)

const (
	// maxRecordLineBytes bounds a single JSONL line accepted from disk.
	// Oversized lines are discarded chunk by chunk without buffering them whole.
	maxRecordLineBytes = 4 << 20
	// pruneWriteBytes forces a retention pass once this much has been appended
	// since the last pass, even if 10 minutes have not elapsed yet.
	pruneWriteBytes = int64(8 << 20)
	pruneInterval   = 10 * time.Minute
)

// RequestMeta describes the request a mask applied to. Fields are scrubbed
// for secret patterns and length-capped before they are written to disk.
type RequestMeta struct {
	Service  string `json:"service,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}

// RecordHit is one grouped hit stored in a record. Head/Len are hints only
// (a key's prefix or first character and its length), never the value.
type RecordHit struct {
	Placeholder string `json:"placeholder,omitempty"`
	Kind        string `json:"kind"`
	By          string `json:"by"`
	Action      string `json:"action,omitempty"`
	Head        string `json:"head,omitempty"`
	Len         int    `json:"len,omitempty"`
	Count       int    `json:"count,omitempty"`
}

// Record is one request that masking changed or held back. It is persisted
// as one JSON line; raw values are never part of it.
type Record struct {
	ID       string      `json:"id"`
	Time     time.Time   `json:"time"`
	Service  string      `json:"service,omitempty"`
	Endpoint string      `json:"endpoint,omitempty"`
	Model    string      `json:"model,omitempty"`
	N        int         `json:"n"`      // all places found, including warn
	Masked   int         `json:"masked"` // places actually replaced (not warn or blocked)
	Warned   int         `json:"warned,omitempty"`
	Blocked  bool        `json:"blocked,omitempty"`
	Hits     []RecordHit `json:"hits,omitempty"`
}

// RecordFilter narrows the records list.
type RecordFilter struct {
	Days        int
	Service     string
	Kind        string
	Query       string
	BlockedOnly bool
	Limit       int
	Offset      int
}

// RecordKindCount is one kind's usage in a record summary.
type RecordKindCount struct {
	Kind     string `json:"kind"`
	Count    int    `json:"count"`
	Requests int    `json:"requests"`
}

// RecordSummary is the aggregate shown above the records list.
type RecordSummary struct {
	Requests  int               `json:"requests"`
	Masked    int               `json:"masked"`
	Warned    int               `json:"warned"`
	Blocked   int               `json:"blocked"`
	ByKind    []RecordKindCount `json:"by_kind"`
	ByService map[string]int    `json:"by_service,omitempty"`
}

// RecordPage is the records API response.
type RecordPage struct {
	Items     []Record      `json:"items"`
	Total     int           `json:"total"`
	Summary   RecordSummary `json:"summary"`
	KeepDays  int           `json:"keep_days"`
	KeepBytes int64         `json:"keep_bytes"`
}

// RecordStore persists metadata-only records under dir. With an empty dir it
// keeps them in memory only (tests and embedded uses).
type RecordStore struct {
	mu                sync.Mutex
	dir               string
	service           string
	mem               []Record
	lastPrune         time.Time
	writtenSincePrune int64
}

// NewRecordStore returns a store writing <YYYY-MM-DD>-<service>.jsonl files
// under dir. An empty dir keeps records in memory only.
func NewRecordStore(dir, service string) *RecordStore {
	return &RecordStore{dir: strings.TrimSpace(dir), service: strings.TrimSpace(service)}
}

var (
	recordsMu    sync.RWMutex
	recordsStore = NewRecordStore("", ServiceProvider)
	recordSeq    atomic.Uint64
)

// ConfigureRecords installs the process-wide record store. The manager and
// the provider-service are pointed at the same directory (next to
// config.json), each with its own service tag so their writes never race.
func ConfigureRecords(dir, service string) {
	store := NewRecordStore(dir, service)
	recordsMu.Lock()
	recordsStore = store
	recordsMu.Unlock()
}

// DefaultRecordStore returns the process-wide store.
func DefaultRecordStore() *RecordStore {
	recordsMu.RLock()
	defer recordsMu.RUnlock()
	return recordsStore
}

// RecordsDir returns the configured records directory ("" = memory only).
func RecordsDir() string {
	recordsMu.RLock()
	defer recordsMu.RUnlock()
	return recordsStore.dir
}

func nextRecordID(now time.Time) string {
	return fmt.Sprintf("%d-%d", now.UnixNano(), recordSeq.Add(1))
}

func safeService(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "other"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "other"
	}
	return b.String()
}

// recordFileDate matches only our own record file names:
// <YYYY-MM-DD>-<non-empty service>.jsonl. Other .jsonl files (e.g. request
// archives or a user's notes.jsonl) never match.
func recordFileDate(name string) (time.Time, bool) {
	const suffix = ".jsonl"
	if len(name) < 18 || !strings.HasSuffix(name, suffix) || name[10] != '-' {
		return time.Time{}, false
	}
	if strings.ContainsAny(name, `/\`) {
		return time.Time{}, false
	}
	day := name[:10]
	t, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil || t.Format("2006-01-02") != day {
		return time.Time{}, false
	}
	return t, true
}

// recordEntryDate returns the file date only for regular (non-symlink,
// non-directory) files that belong to this store.
func recordEntryDate(e os.DirEntry) (time.Time, bool) {
	if e == nil || e.IsDir() || e.Type()&os.ModeType != 0 {
		return time.Time{}, false
	}
	d, ok := recordFileDate(e.Name())
	if !ok {
		return time.Time{}, false
	}
	info, err := e.Info()
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}, false
	}
	return d, true
}

func cleanMetaField(s string, maxRunes int) string {
	s = strings.TrimSpace(Scrub(s))
	if maxRunes > 0 {
		r := []rune(s)
		if len(r) > maxRunes {
			r = r[:maxRunes]
		}
		s = string(r)
	}
	return strings.TrimSpace(s)
}

// Add appends one record. Failures are logged and swallowed: keeping records
// must never break a request (the same rule magpie follows).
func (s *RecordStore) Add(r Record) {
	if s == nil {
		return
	}
	now := time.Now()
	if r.Time.IsZero() {
		r.Time = now
	}
	if r.ID == "" {
		r.ID = nextRecordID(now)
	}
	if r.Service == "" {
		r.Service = s.service
	}
	if r.Service == "" {
		r.Service = "other"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir == "" {
		s.mem = append(s.mem, r)
		if len(s.mem) > 2000 {
			s.mem = append([]Record(nil), s.mem[len(s.mem)-2000:]...)
		}
		return
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		slog.Warn("redaction records mkdir failed", "dir", s.dir, "error", err)
		return
	}
	b, err := json.Marshal(r)
	if err != nil {
		slog.Warn("redaction record marshal failed", "error", err)
		return
	}
	b = append(b, '\n')
	path := filepath.Join(s.dir, r.Time.Local().Format("2006-01-02")+"-"+safeService(r.Service)+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		slog.Warn("redaction record open failed", "path", path, "error", err)
		return
	}
	n, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil {
		slog.Warn("redaction record write failed", "path", path, "error", werr)
		return
	}
	if cerr != nil {
		slog.Warn("redaction record close failed", "path", path, "error", cerr)
		return
	}
	s.writtenSincePrune += int64(n)
	if s.lastPrune.IsZero() || now.Sub(s.lastPrune) >= pruneInterval || s.writtenSincePrune >= pruneWriteBytes {
		s.pruneLocked(now)
	}
}

// pruneLocked applies the retention policy. Age is judged by the date in the
// file name (<YYYY-MM-DD>-...), not ModTime: appending or touching an old file
// must not keep expired records alive, and copying files must not expire fresh
// ones early. Caller must hold s.mu.
func (s *RecordStore) pruneLocked(now time.Time) {
	s.lastPrune = now
	s.writtenSincePrune = 0
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("redaction records prune readdir failed", "dir", s.dir, "error", err)
		}
		return
	}
	cutoff := now.AddDate(0, 0, -RecordKeepDays)
	type fileInfo struct {
		path string
		name string
		size int64
		date time.Time
	}
	var files []fileInfo
	var total int64
	for _, e := range entries {
		date, ok := recordEntryDate(e)
		if !ok {
			continue
		}
		p := filepath.Join(s.dir, e.Name())
		if date.Before(cutoff) {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				slog.Warn("redaction record prune remove failed", "path", p, "error", err)
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfo{path: p, name: e.Name(), size: info.Size(), date: date})
		total += info.Size()
	}
	if total <= RecordKeepBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].date.Equal(files[j].date) {
			return files[i].name < files[j].name
		}
		return files[i].date.Before(files[j].date)
	})
	for _, f := range files {
		if total <= RecordKeepBytes {
			break
		}
		if err := os.Remove(f.path); err == nil || os.IsNotExist(err) {
			total -= f.size
		} else {
			slog.Warn("redaction record size prune failed", "path", f.path, "error", err)
		}
	}
}

// readRecordLines streams newline-delimited records without ever buffering
// more than maxRecordLineBytes for one line. A corrupt or oversized line is
// skipped on its own and never aborts the rest of the file.
func readRecordLines(r io.Reader, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	line := make([]byte, 0, 4096)
	discard := false
	for {
		frag, err := br.ReadSlice('\n')
		if !discard {
			if len(line)+len(frag) > maxRecordLineBytes {
				discard = true
				line = line[:0]
			} else {
				line = append(line, frag...)
			}
		}
		if err != nil {
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if !discard {
				if t := bytes.TrimSpace(line); len(t) > 0 {
					fn(t)
				}
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if !discard {
			if t := bytes.TrimSpace(line); len(t) > 0 {
				fn(t)
			}
		}
		line = line[:0]
		discard = false
	}
}

func (s *RecordStore) readAll() []Record {
	if s.dir == "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		return append([]Record(nil), s.mem...)
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("redaction records readdir failed", "dir", s.dir, "error", err)
		}
		return nil
	}
	var out []Record
	for _, e := range entries {
		if _, ok := recordEntryDate(e); !ok {
			continue
		}
		path := filepath.Join(s.dir, e.Name())
		f, err := os.Open(path)
		if err != nil {
			slog.Warn("redaction record open for read failed", "path", path, "error", err)
			continue
		}
		rerr := readRecordLines(f, func(line []byte) {
			var r Record
			if json.Unmarshal(line, &r) != nil || r.Time.IsZero() {
				return
			}
			out = append(out, r)
		})
		_ = f.Close()
		if rerr != nil {
			slog.Warn("redaction record read failed", "path", path, "error", rerr)
		}
	}
	return out
}

func recordHasKind(r Record, kind string) bool {
	for _, h := range r.Hits {
		if strings.EqualFold(h.Kind, kind) {
			return true
		}
	}
	return false
}

func recordMatches(r Record, q string) bool {
	needle := strings.ToLower(q)
	if strings.Contains(strings.ToLower(r.Model), needle) || strings.Contains(strings.ToLower(r.Endpoint), needle) || strings.Contains(strings.ToLower(r.Service), needle) {
		return true
	}
	for _, h := range r.Hits {
		if strings.Contains(strings.ToLower(h.Kind), needle) || strings.Contains(strings.ToLower(h.By), needle) || strings.Contains(strings.ToLower(h.Placeholder), needle) {
			return true
		}
	}
	return false
}

// List returns filtered records newest first, with a summary over all matched
// records (before pagination).
func (s *RecordStore) List(f RecordFilter) RecordPage {
	if s == nil {
		return RecordPage{Items: []Record{}, KeepDays: RecordKeepDays, KeepBytes: RecordKeepBytes}
	}
	all := s.readAll()
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Time.Equal(all[j].Time) {
			return all[i].ID > all[j].ID
		}
		return all[i].Time.After(all[j].Time)
	})

	var since time.Time
	if f.Days > 0 {
		since = time.Now().AddDate(0, 0, -f.Days)
	}
	kind := strings.ToUpper(strings.TrimSpace(f.Kind))
	service := strings.TrimSpace(f.Service)
	q := strings.TrimSpace(f.Query)

	matched := make([]Record, 0, len(all))
	for _, r := range all {
		if !since.IsZero() && r.Time.Before(since) {
			continue
		}
		if service != "" && r.Service != service {
			continue
		}
		if f.BlockedOnly && !r.Blocked {
			continue
		}
		if kind != "" && !recordHasKind(r, kind) {
			continue
		}
		if q != "" && !recordMatches(r, q) {
			continue
		}
		matched = append(matched, r)
	}

	summary := summarizeRecords(matched)
	total := len(matched)
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		matched = []Record{}
	} else {
		end := total
		if limit < total-offset {
			end = offset + limit
		}
		matched = matched[offset:end]
	}
	if matched == nil {
		matched = []Record{}
	}
	return RecordPage{
		Items:     matched,
		Total:     total,
		Summary:   summary,
		KeepDays:  RecordKeepDays,
		KeepBytes: RecordKeepBytes,
	}
}

func summarizeRecords(records []Record) RecordSummary {
	// ByKind 与 Items 同纪律：无命中时序列化为 []，不是 null——前端跨版本
	// 直接读 .length/.slice 不再需要判空兜底。
	sum := RecordSummary{ByService: map[string]int{}, ByKind: []RecordKindCount{}}
	kindCounts := map[string]*RecordKindCount{}
	for _, r := range records {
		sum.Requests++
		sum.Masked += r.Masked
		sum.Warned += r.Warned
		if r.Blocked {
			sum.Blocked++
		}
		sum.ByService[r.Service]++
		seen := map[string]bool{}
		for _, h := range r.Hits {
			kc := kindCounts[h.Kind]
			if kc == nil {
				kc = &RecordKindCount{Kind: h.Kind}
				kindCounts[h.Kind] = kc
			}
			kc.Count += h.Count
			if !seen[h.Kind] {
				seen[h.Kind] = true
				kc.Requests++
			}
		}
	}
	for _, kc := range kindCounts {
		sum.ByKind = append(sum.ByKind, *kc)
	}
	sort.Slice(sum.ByKind, func(i, j int) bool {
		if sum.ByKind[i].Count != sum.ByKind[j].Count {
			return sum.ByKind[i].Count > sum.ByKind[j].Count
		}
		return sum.ByKind[i].Kind < sum.ByKind[j].Kind
	})
	if len(sum.ByService) == 0 {
		sum.ByService = nil
	}
	return sum
}

// Clear removes this store's record files (<YYYY-MM-DD>-<service>.jsonl) in
// the store directory, or the in-memory slice when no directory is configured.
// Unrelated .jsonl files, subdirectories and symlinks are left untouched. All
// eligible files are attempted even when some removals fail.
func (s *RecordStore) Clear() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir == "" {
		s.mem = nil
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if _, ok := recordEntryDate(e); !ok {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RecordOutbound records one request's grouped hits under the process-wide
// store. It is safe to call from any module (provider handler, 40080 proxy,
// a future gateway); nothing is recorded when there are no hits.
func RecordOutbound(meta RequestMeta, hits []Hit, blocked bool) {
	if len(hits) == 0 {
		return
	}
	now := time.Now()
	r := Record{
		ID:       nextRecordID(now),
		Time:     now,
		Service:  safeService(meta.Service),
		Endpoint: cleanMetaField(meta.Endpoint, 160),
		Model:    cleanMetaField(meta.Model, 120),
		Blocked:  blocked,
	}
	for _, h := range hits {
		rh := RecordHit{
			Placeholder: h.Placeholder,
			Kind:        h.Kind,
			By:          h.By,
			Action:      h.Action,
			Head:        h.Head,
			Len:         h.Len,
			Count:       h.Count,
		}
		if rh.Count <= 0 {
			rh.Count = 1
		}
		r.Hits = append(r.Hits, rh)
		r.N += rh.Count
		switch {
		case rh.Action == "warn":
			r.Warned += rh.Count
		case !blocked:
			r.Masked += rh.Count
		}
	}
	DefaultRecordStore().Add(r)
}

// MaskJSONRequest masks an OpenAI-Chat-shaped body with the saved config and
// records a metadata-only entry when a value was found or blocked. It is the
// single entry point for custom handlers (provider service) while NewProxy
// covers transparent HTTP gateways (40080).
func MaskJSONRequest(body []byte, meta RequestMeta) ([]byte, int, []Hit, error) {
	out, raw, err := MaskJSON(body)
	n := MaskedPlaces(raw)
	hits := GroupHits(raw)
	if len(hits) > 0 {
		RecordOutbound(meta, hits, IsBlocked(err))
	}
	return out, n, hits, err
}

// ListRecords queries the process-wide store.
func ListRecords(f RecordFilter) RecordPage {
	return DefaultRecordStore().List(f)
}

// ClearRecords clears the process-wide store.
func ClearRecords() error {
	return DefaultRecordStore().Clear()
}
