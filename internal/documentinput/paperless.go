package documentinput

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// errPaperlessTooLarge reports a response over its read limit. For one
// document's original download it rejects only that document.
var errPaperlessTooLarge = errors.New("paperless response exceeds limit")

// errPaperlessNotFound reports a missing resource. For a sweep page it means
// that the tagged documents no longer fill that many pages; for one listed
// document's original download it rejects only that document.
var errPaperlessNotFound = errors.New("paperless resource not found")

// paperlessFileLimit bounds one original download.
const paperlessFileLimit = 10 << 20

// paperlessPollBytes bounds the original bytes one poll holds: at most three
// originals of the largest size.
const paperlessPollBytes = 30 << 20

// paperlessRejectedMemory bounds how many rejected documents a cursor keeps.
const paperlessRejectedMemory = 50

// Imported reports which of keys the source has already imported. A nil
// Imported reports none.
type Imported func(keys []string) (map[string]bool, error)

type paperlessDocument struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Name  string `json:"original_file_name"`
}

// Paperless reads the originals of documents with the configured tag. Each
// poll first looks at the ten newest tagged documents, so a new document
// arrives with the next poll, and then continues the sweep through all tagged
// documents page by page, which also finds a document tagged after newer ones
// were imported. Documents the source has imported or rejected are not
// downloaded again, and a poll holds at most 30 MiB of originals; a page the
// budget cuts short is continued by the next poll.
func Paperless(ctx context.Context, c Config, cursor Cursor, imported Imported) ([]Candidate, Cursor, error) {
	if err := c.Validate(); err != nil {
		return nil, cursor, err
	}
	u, err := url.Parse(c.PaperlessURL)
	if err != nil || u.Host == "" {
		return nil, cursor, errors.New("paperless not configured")
	}
	transport := &http.Transport{Proxy: nil, TLSClientConfig: c.TLS(u.Hostname()), ResponseHeaderTimeout: 8 * time.Second, MaxConnsPerHost: 1, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("document input redirects refused") }}
	get := func(path string, limit int64) ([]byte, http.Header, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.PaperlessURL, "/")+path, nil)
		if e != nil {
			return nil, nil, e
		}
		req.Header.Set("Authorization", "Token "+c.PaperlessToken)
		res, e := client.Do(req)
		if e != nil {
			return nil, nil, errors.New("paperless connection failed")
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode == http.StatusNotFound {
			return nil, nil, errPaperlessNotFound
		}
		if res.StatusCode != http.StatusOK {
			return nil, nil, errors.New("paperless rejected read request")
		}
		if res.ContentLength > limit {
			return nil, nil, errPaperlessTooLarge
		}
		raw, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if e != nil {
			// A broken-off read is a transport failure, never a size verdict.
			return nil, nil, errors.New("paperless connection failed")
		}
		if int64(len(raw)) > limit {
			return nil, nil, errPaperlessTooLarge
		}
		return raw, res.Header, nil
	}
	list := func(query string) ([]paperlessDocument, bool, error) {
		raw, _, e := get("/api/documents/?page_size=10&"+query+"&tags__id__all="+strconv.Itoa(c.PaperlessTag), 1<<20)
		if e != nil {
			return nil, false, e
		}
		var response struct {
			Next    *string             `json:"next"`
			Results []paperlessDocument `json:"results"`
		}
		if json.Unmarshal(raw, &response) != nil || len(response.Results) > 10 {
			return nil, false, errors.New("invalid bounded paperless inventory")
		}
		for _, item := range response.Results {
			if item.ID < 1 {
				return nil, false, errors.New("invalid paperless document identity")
			}
		}
		return response.Results, response.Next != nil, nil
	}
	next := cursor
	next.PaperlessRejected = slices.Clone(cursor.PaperlessRejected)
	out := []Candidate{}
	seen := map[int64]bool{}
	var held int64
	// fetch downloads the originals of items new to the source, in order,
	// while the poll has room, and reports whether it reached the end.
	fetch := func(items []paperlessDocument) (bool, error) {
		keys := make([]string, len(items))
		for i, item := range items {
			keys[i] = strconv.FormatInt(item.ID, 10)
		}
		known := map[string]bool{}
		if imported != nil && len(keys) > 0 {
			var e error
			if known, e = imported(keys); e != nil {
				return false, e
			}
		}
		for i, item := range items {
			if seen[item.ID] || known[keys[i]] || slices.Contains(next.PaperlessRejected, item.ID) {
				continue
			}
			if held+paperlessFileLimit > paperlessPollBytes {
				return false, nil
			}
			seen[item.ID] = true
			body, header, e := get("/api/documents/"+keys[i]+"/download/?original=true", paperlessFileLimit)
			rejected := ""
			switch {
			case errors.Is(e, errPaperlessTooLarge):
				rejected = "paperless document exceeds the file size limit"
			case errors.Is(e, errPaperlessNotFound):
				// Listed, but deleted before its download.
				rejected = "paperless document original not found"
			}
			if rejected != "" {
				// It cannot be imported: report it once, then skip it. The rest
				// of the page still imports.
				out = append(out, Candidate{Key: keys[i], Rejected: rejected})
				next.RejectPaperless(keys[i])
				continue
			}
			if e != nil {
				return false, e
			}
			name := item.Name
			if _, params, e := mime.ParseMediaType(header.Get("Content-Disposition")); e == nil && params["filename"] != "" {
				name = params["filename"]
			}
			if name == "" {
				name = item.Title + ".pdf"
			}
			out = append(out, Candidate{Key: keys[i], Name: name, Bytes: body})
			held += int64(len(body))
		}
		return true, nil
	}
	// The API filters ids only by exact value or list, so the newest
	// documents come from a descending order, not from an id bound.
	newest, _, err := list("ordering=-id")
	if err != nil {
		return nil, cursor, err
	}
	slices.SortFunc(newest, func(a, b paperlessDocument) int { return cmp.Compare(a.ID, b.ID) })
	complete, err := fetch(newest)
	if err != nil {
		return nil, cursor, err
	}
	if !complete {
		// The newest documents filled the poll; the sweep waits.
		return out, next, nil
	}
	page := cursor.Page
	if page < 1 || page > 10000 {
		page = 1
	}
	items, more, err := list("ordering=id&page=" + strconv.Itoa(page))
	if errors.Is(err, errPaperlessNotFound) && page > 1 {
		// Fewer tagged documents than before no longer fill this page.
		page = 1
		items, more, err = list("ordering=id&page=1")
	}
	if err != nil {
		return nil, cursor, err
	}
	if complete, err = fetch(items); err != nil {
		return nil, cursor, err
	}
	next.Page = page
	if complete {
		next.Page = 1
		if more {
			next.Page = page + 1
		}
	}
	return out, next, nil
}

// RejectPaperless remembers a Paperless document that cannot be imported, so
// later polls neither download nor report it again. The cursor keeps the 50
// most recent rejections; an older one is reported again once per sweep.
func (c *Cursor) RejectPaperless(key string) {
	id, err := strconv.ParseInt(key, 10, 64)
	if err != nil || id < 1 || slices.Contains(c.PaperlessRejected, id) {
		return
	}
	c.PaperlessRejected = append(c.PaperlessRejected, id)
	if extra := len(c.PaperlessRejected) - paperlessRejectedMemory; extra > 0 {
		c.PaperlessRejected = c.PaperlessRejected[extra:]
	}
}
