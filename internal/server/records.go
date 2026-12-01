package server

import (
	"net/http"
	"strconv"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-library/internal/store"
)

// Listed fields only (docs/records.md in pocket-homelab-core): GET
// /api/v1/pocket/records under its own link scope, pocket:records. A reader
// that analyses (Pocket Insights) gets the person's books with their reading
// state, finished reads and reading sessions, cut down to the fields listed
// here: never a book's file, a path on disk, a description, a highlight's
// text or a note.

// recordsSchema is the contract version; raise it when a listed field
// changes its meaning or shape.
const recordsSchema = "1"

// recordsLink answers for the link scope and the manifest offer (the kinds
// need the server; see (*Server).records).
var recordsLink = &core.Records{Schema: recordsSchema}

var (
	recordBookFields = []string{"id", "title", "subtitle", "authors[]", "series", "series_index", "isbn", "language", "publisher", "published",
		"kind", "pages", "words", "tags[]", "formats[]", "added_at", "status", "rating", "favorite", "percentage", "started_at", "finished_at",
		"last_read_at", "times_read", "updated_at", "sessions", "minutes", "highlights"}
	recordReadFields    = []string{"id", "book_id", "title", "author", "status", "started_at", "finished_at", "day"}
	recordSessionFields = []string{"id", "book_id", "title", "author", "day", "started_at", "ended_at", "seconds", "minutes", "pages", "start_pct", "end_pct", "source", "estimated"}
)

// recordBook is one book the person has to do with: its details (no file,
// path or description) and where they stand with it.
type recordBook struct {
	ID          int64    `json:"id"`
	Title       string   `json:"title"`
	Subtitle    string   `json:"subtitle"`
	Authors     []string `json:"authors"`
	Series      string   `json:"series"`
	SeriesIndex float64  `json:"series_index"`
	ISBN        string   `json:"isbn"`
	Language    string   `json:"language"`
	Publisher   string   `json:"publisher"`
	Published   string   `json:"published"`
	Kind        string   `json:"kind"`
	Pages       int      `json:"pages"`
	Words       int      `json:"words"`
	Tags        []string `json:"tags"`
	Formats     []string `json:"formats"`
	AddedAt     string   `json:"added_at"`
	Status      string   `json:"status"` // '' | want | reading | read | dnf
	Rating      int      `json:"rating"` // 0..10 half stars
	Favorite    bool     `json:"favorite"`
	Percentage  float64  `json:"percentage"`
	StartedAt   string   `json:"started_at"`
	FinishedAt  string   `json:"finished_at"`
	LastReadAt  string   `json:"last_read_at"`
	TimesRead   int      `json:"times_read"`
	UpdatedAt   string   `json:"updated_at"`
	Sessions    int      `json:"sessions"`
	Minutes     int      `json:"minutes"`
	Highlights  int      `json:"highlights"` // how many, never their text
}

type recordRead struct {
	ID         int64  `json:"id"`
	BookID     int64  `json:"book_id"`
	Title      string `json:"title"`
	Author     string `json:"author"`
	Status     string `json:"status"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	Day        string `json:"day"`
}

type recordSession struct {
	ID        int64   `json:"id"`
	BookID    int64   `json:"book_id"`
	Title     string  `json:"title"`
	Author    string  `json:"author"`
	Day       string  `json:"day"`
	StartedAt string  `json:"started_at"`
	EndedAt   string  `json:"ended_at"`
	Seconds   int     `json:"seconds"`
	Minutes   int     `json:"minutes"`
	Pages     int     `json:"pages"`
	StartPct  float64 `json:"start_pct"`
	EndPct    float64 `json:"end_pct"`
	Source    string  `json:"source"`
	Estimated bool    `json:"estimated"`
}

// readingOf gathers one person's books (those with a state, a session or a
// highlight, as the export does), reads and sessions.
type readingOf struct {
	books    map[int64]*store.Book
	order    []int64
	reads    []store.Read
	sessions []store.ReadingSession
	anns     map[int64]int
}

func (s *Server) readingOf(r *http.Request) (*readingOf, error) {
	ctx := r.Context()
	u := userFrom(ctx)
	out := &readingOf{books: map[int64]*store.Book{}, anns: map[int64]int{}}
	ids, err := s.store.ChangedUserBooks(ctx, u.ID, "", 1000000)
	if err != nil {
		return nil, err
	}
	if out.sessions, err = s.store.Sessions(ctx, u.ID, store.SessionFilter{}); err != nil {
		return nil, err
	}
	if out.reads, err = s.store.Reads(ctx, u.ID, 0, "", ""); err != nil {
		return nil, err
	}
	anns, err := s.store.Annotations(ctx, u.ID, store.AnnotationFilter{})
	if err != nil {
		return nil, err
	}
	add := func(id int64) {
		if _, ok := out.books[id]; ok {
			return
		}
		b, err := s.store.GetBookAny(ctx, id)
		if err != nil {
			b = nil
		}
		out.books[id] = b
		out.order = append(out.order, id)
	}
	for _, id := range ids {
		add(id)
	}
	for _, x := range out.sessions {
		add(x.BookID)
	}
	for _, rd := range out.reads {
		add(rd.BookID)
	}
	for _, a := range anns {
		out.anns[a.BookID]++
		add(a.BookID)
	}
	return out, nil
}

func titleAuthor(b *store.Book) (string, string) {
	if b == nil {
		return "", ""
	}
	author := ""
	if len(b.Authors) > 0 {
		author = b.Authors[0].Name
	}
	return b.Title, author
}

func roundMinutes(seconds int) int { return (seconds + 30) / 60 }

// records is the route of listed fields for the person the request acts for.
func (s *Server) records() *core.Records {
	return &core.Records{
		Schema: recordsSchema,
		Meta: func(r *http.Request) (map[string]any, error) {
			return map[string]any{"app": "pocket-library", "version": Version}, nil
		},
		Kinds: []core.RecordKind{
			{Kind: "book", Fields: recordBookFields, List: func(r *http.Request) (map[string]any, error) {
				rd, err := s.readingOf(r)
				if err != nil {
					return nil, err
				}
				u := userFrom(r.Context())
				secs, count := map[int64]int{}, map[int64]int{}
				for _, x := range rd.sessions {
					secs[x.BookID] += x.Seconds
					count[x.BookID]++
				}
				out := map[string]any{}
				for _, id := range rd.order {
					b := rd.books[id]
					if b == nil {
						continue // gone from the library
					}
					ub, err := s.store.GetUserBook(r.Context(), u.ID, id)
					if err != nil {
						return nil, err
					}
					rb := recordBook{ID: id, Title: b.Title, Subtitle: b.Subtitle, Series: b.Series, SeriesIndex: b.SeriesIndex, ISBN: b.ISBN,
						Language: b.Language, Publisher: b.Publisher, Published: b.Published, Kind: b.Kind, Pages: b.Pages, Words: b.Words,
						Tags: b.Tags, Formats: b.Formats, AddedAt: b.AddedAt, Status: ub.Status, Rating: ub.Rating, Favorite: ub.Favorite,
						Percentage: ub.Percentage, StartedAt: ub.StartedAt, FinishedAt: ub.FinishedAt, LastReadAt: ub.LastReadAt,
						TimesRead: ub.TimesRead, UpdatedAt: ub.UpdatedAt, Sessions: count[id], Minutes: roundMinutes(secs[id]), Highlights: rd.anns[id],
						Authors: []string{}}
					for _, a := range b.Authors {
						rb.Authors = append(rb.Authors, a.Name)
					}
					out[strconv.FormatInt(id, 10)] = rb
				}
				return out, nil
			}},
			{Kind: "read", Fields: recordReadFields, List: func(r *http.Request) (map[string]any, error) {
				rd, err := s.readingOf(r)
				if err != nil {
					return nil, err
				}
				out := map[string]any{}
				for _, x := range rd.reads {
					t, a := titleAuthor(rd.books[x.BookID])
					out[strconv.FormatInt(x.ID, 10)] = recordRead{ID: x.ID, BookID: x.BookID, Title: t, Author: a, Status: x.Status,
						StartedAt: x.StartedAt, FinishedAt: x.FinishedAt, Day: x.Day}
				}
				return out, nil
			}},
			{Kind: "session", Fields: recordSessionFields, List: func(r *http.Request) (map[string]any, error) {
				rd, err := s.readingOf(r)
				if err != nil {
					return nil, err
				}
				out := map[string]any{}
				for _, x := range rd.sessions {
					t, a := titleAuthor(rd.books[x.BookID])
					out[strconv.FormatInt(x.ID, 10)] = recordSession{ID: x.ID, BookID: x.BookID, Title: t, Author: a, Day: x.Day,
						StartedAt: x.StartedAt, EndedAt: x.EndedAt, Seconds: x.Seconds, Minutes: roundMinutes(x.Seconds), Pages: x.Pages,
						StartPct: x.StartPct, EndPct: x.EndPct, Source: x.Source, Estimated: x.Estimated}
				}
				return out, nil
			}},
		},
	}
}
