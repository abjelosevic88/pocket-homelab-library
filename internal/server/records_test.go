package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-library/internal/store"
)

// recordsFixture puts Library behind a fake Core whose pcx_<ana|bob>_<records|
// export> tokens are links acting for that person with pocket:records or
// move:export.
func recordsFixture(t *testing.T) *devFixture {
	t.Helper()
	f := newDevFixture(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		parts := strings.SplitN(strings.TrimPrefix(in["token"], "pcx_"), "_", 2)
		if r.URL.Path != "/api/v1/auth/introspect" || len(parts) != 2 {
			_ = json.NewEncoder(w).Encode(map[string]any{"active": false})
			return
		}
		person := f.bob
		if parts[0] == "ana" {
			person = f.ana
		}
		scope := map[string]string{"records": core.ScopeRecords, "export": core.ScopeMoveExport}[parts[1]]
		_ = json.NewEncoder(w).Encode(map[string]any{"active": true, "kind": "delegated", "scope": scope, "audience": "library",
			"user": map[string]any{"id": person.ID, "email": person.Email, "name": person.Name, "role": "member"}, "app": map[string]any{"id": 9, "slug": "insights"}})
	}))
	t.Cleanup(fake.Close)
	f.s.core = core.New(fake.URL, core.Options{DB: f.st.DB, Token: "synthetic-application-token"})
	return f
}

const (
	secretHighlight = "The bridge stood for four centuries over the river"
	secretNote      = "Remember to tell Ana about this chapter"
)

// seedReading gives Ana two books with a state, reads, sessions and a
// highlight, and Bob a book of his own.
func seedReading(t *testing.T, f *devFixture) (ana2, bobBook int64) {
	t.Helper()
	ctx := context.Background()
	b, err := f.st.GetBookAny(ctx, f.book)
	if err != nil {
		t.Fatal(err)
	}
	ana2, err = f.st.CreateBook(ctx, b.LibraryID, "/mesa selimovic - dervis i smrt", store.BookMeta{Title: "Derviš i smrt", Subtitle: "Roman",
		Authors: []string{"Meša Selimović"}, Language: "sr", Publisher: "Svjetlost", Published: "1966", ISBN: "9788652117567",
		Series: "Selected works", SeriesIndex: 2, Tags: []string{"classics", "novel"}, Pages: 412, Words: 120000, Kind: "book",
		Description: "A long description that is never listed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpsertFile(ctx, &store.File{BookID: ana2, LibraryID: b.LibraryID, Path: "/secret/path/dervis.epub", Format: "epub", Size: 10, MTime: 1}); err != nil {
		t.Fatal(err)
	}
	bobBook, err = f.st.CreateBook(ctx, b.LibraryID, "/someone - bobs book", store.BookMeta{Title: "Bob's private book", Authors: []string{"Bob Author"}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 20, 20, 0, 0, 0, time.UTC)
	for i, bk := range []int64{f.book, ana2} {
		if _, err := f.st.RecordSession(ctx, f.ana.ID, store.SessionReport{BookID: bk, FileID: f.file, Device: "Kobo", Source: "koreader",
			At: at.Add(time.Duration(i) * 24 * time.Hour), Pct: 0.4, PrevPct: 0.1, Seconds: 1800, Pages: 25}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.st.SetStatus(ctx, f.ana.ID, f.book, "reading", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.SetStatus(ctx, f.ana.ID, f.book, "read", "2026-11-25"); err != nil {
		t.Fatal(err)
	}
	rating, fav := 9, true
	if _, err := f.st.UpdateUserBook(ctx, f.ana.ID, f.book, &rating, &fav, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.st.SetProgress(ctx, f.ana.ID, ana2, store.Progress{Percentage: 0.4, Device: "Kobo", At: at.Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SaveAnnotation(ctx, f.ana.ID, &store.Annotation{BookID: f.book, Kind: "highlight", Text: secretHighlight, Note: secretNote, Source: "web"}); err != nil {
		t.Fatal(err)
	}
	// Bob's reading
	if _, err := f.st.RecordSession(ctx, f.bob.ID, store.SessionReport{BookID: bobBook, Device: "web", At: at, Pct: 0.2, PrevPct: 0, Seconds: 600}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.SetStatus(ctx, f.bob.ID, bobBook, "read", "2026-11-21"); err != nil {
		t.Fatal(err)
	}
	return ana2, bobBook
}

func TestRecordsContract(t *testing.T) {
	f := recordsFixture(t)
	_, bobBook := seedReading(t, f)

	code, body := f.raw("pcx_ana_records", "GET", core.RecordsPath, "", nil)
	if code != 200 {
		t.Fatalf("records: %d %s", code, body)
	}
	if p := os.Getenv("LIBRARY_RECORDS_FIXTURE"); p != "" {
		_ = os.WriteFile(p, body, 0o644)
	}
	var out core.RecordList
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Format != core.RecordsFormat || !out.Filtered || !out.Full || out.Meta["schema_version"] != "1" || out.Meta["app"] != "pocket-library" {
		t.Fatalf("answer: %+v", out)
	}
	// every listed field is in at least one record of its kind
	present := map[string]map[string]bool{}
	counts := map[string]int{}
	for _, c := range out.Changes {
		counts[c.Kind]++
		if present[c.Kind] == nil {
			present[c.Kind] = map[string]bool{}
		}
		for _, p := range core.RecordPaths(c.Record) {
			present[c.Kind][p] = true
		}
	}
	for kind, fields := range f.s.records().Contract() {
		for _, fl := range fields {
			if !present[kind][fl] {
				t.Errorf("%s: listed field %s is in no record", kind, fl)
			}
		}
	}
	if counts["book"] != 2 || counts["read"] != 1 || counts["session"] != 2 {
		t.Fatalf("counts %v", counts)
	}
	// none of Bob's reading, none of what is kept private
	for _, s := range []string{"Bob's private book", "Bob Author", secretHighlight, secretNote, "never listed", "/secret/path", "dervis.epub", "Kobo", "locator"} {
		if strings.Contains(string(body), s) {
			t.Errorf("the answer holds %q", s)
		}
	}
	for _, c := range out.Changes {
		if m, _ := c.Record.(map[string]any); m != nil && (m["book_id"] == float64(bobBook) || m["id"] == float64(bobBook) && c.Kind == "book") {
			t.Errorf("bob's %s %s listed", c.Kind, c.ID)
		}
	}

	// the scope opens this route only; move:export does not open it
	for _, c := range []struct {
		tok, method, path string
		want              int
	}{
		{"pcx_ana_records", "GET", core.RecordsPath, 200},
		{"pcx_ana_records", "GET", "/api/v1/export.json", 403},
		{"pcx_ana_records", "GET", core.PortablePath, 403},
		{"pcx_ana_records", "GET", "/api/v1/books", 403},
		{"pcx_ana_records", "GET", "/api/v1/sessions", 403},
		{"pcx_ana_records", "POST", core.RecordsPath, 405}, // no such route
		{"pcx_ana_export", "GET", core.RecordsPath, 403},
		{"pcx_ana_export", "GET", "/api/v1/export.json", 200},
	} {
		if code, b := f.raw(c.tok, c.method, c.path, "", nil); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%.200s)", c.tok, c.method, c.path, code, c.want, b)
		}
	}
	// Bob through his own link sees his book only
	_, bob := f.raw("pcx_bob_records", "GET", core.RecordsPath, "", nil)
	if !strings.Contains(string(bob), "Bob's private book") || strings.Contains(string(bob), "Derviš") {
		t.Fatalf("bob's answer: %s", bob)
	}
}
