package redaction

import (
	"bufio"
	"encoding/json"
	"fmt"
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

// RequestMeta describes the request a mask applied to. No raw values go in
// here; it is written to the records file verbatim.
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
	Masked   int         `json:"masked"` // places replaced or held back (not warn)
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
	mu        sync.Mutex
	dir       string
	service   string
	mem       []Record
	lastPrune time.Time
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

// Add appends one record. Failures are swallowed: keeping records must never
// break a request (the same rule magpie follows).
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
		return
	}
	path := filepath.Join(s.dir, r.Time.Local().Format("2006-01-02")+"-"+safeService(r.Service)+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	if b, err := json.Marshal(r); err == nil {
		b = append(b, '\n')
		_, _ = f.Write(b)
	}
	_ = f.Close()
	s.pruneLocked(now)
}

func (s *RecordStore) pruneLocked(now time.Time) {
	if !s.lastPrune.IsZero() && now.Sub(s.lastPrune) < 10*time.Minute {
		return
	}
	s.lastPrune = now
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	cutoff := now.AddDate(0, 0, -RecordKeepDays)
	type fileInfo struct {
		path string
		size int64
		mod  time.Time
	}
	var files []fileInfo
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
			continue
		}
		files = append(files, fileInfo{path: filepath.Join(s.dir, e.Name()), size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	if total <= RecordKeepBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= RecordKeepBytes {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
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
		return nil
	}
	var out []Record
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var r Record
			if json.Unmarshal([]byte(line), &r) != nil || r.Time.IsZero() {
				continue
			}
			out = append(out, r)
		}
		_ = f.Close()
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
		end := offset + limit
		if end > total {
			end = total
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
	sum := RecordSummary{ByService: map[string]int{}}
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

// Clear removes every .jsonl file in the store directory (or the in-memory
// slice when no directory is configured).
func (s *RecordStore) Clear() error {
	if s == nil {
		return nil
	}
	if s.dir == "" {
		s.mu.Lock()
		s.mem = nil
		s.mu.Unlock()
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// RecordOutbound records one request's grouped hits under the process-wide
// store. It is safe to call from any module (30080 handler, 40080 proxy, a
// future gateway); nothing is recorded when there are no hits.
func RecordOutbound(meta RequestMeta, hits []Hit, blocked bool) {
	if len(hits) == 0 {
		return
	}
	now := time.Now()
	r := Record{
		ID:       nextRecordID(now),
		Time:     now,
		Service:  strings.TrimSpace(meta.Service),
		Endpoint: strings.TrimSpace(meta.Endpoint),
		Model:    strings.TrimSpace(meta.Model),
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
		if rh.Action != "warn" {
			r.Masked += rh.Count
		} else {
			r.Warned += rh.Count
		}
	}
	DefaultRecordStore().Add(r)
}

// MaskJSONRequest masks an OpenAI-Chat-shaped body with the saved config and
// records a metadata-only entry when a value was found or blocked. It is the
// single entry point for custom handlers (30080) while NewProxy covers
// transparent HTTP gateways (40080).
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
