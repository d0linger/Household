package documentinput

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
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

// errPaperlessNoTime reports a poll that had too little time for the download
// due in the turn of the pass that went first: a late start, a slow look-up
// of the source's imports, or a gone sweep page that made the sweep start
// over took the time that the pass keeps for one download after its list.
// The poll reports it as a failure rather than pass for a poll that
// completed, so that the source does not show itself ready while its
// originals wait; a sweep that started over keeps its new start.
var errPaperlessNoTime = errors.New("paperless poll ran out of time before the download due in its turn")

// errPaperlessNoRevision reports that Paperless listed a document without a
// time of its last change in RFC 3339 form. Its key names no revision, so a
// later change of its original would pass unnoticed: every poll reports that,
// from the poll that lists such a document until a sweep through all tagged
// documents has listed none (PaperlessUnrevised), so that the source does not
// show itself ready in between, but it fails no poll. A poll whose only
// failure it is returns its work as a partial poll, also when it made none,
// so intake goes on as after a poll that succeeded, and such a document is
// still imported once. A poll that fails for another reason reports that
// failure.
var errPaperlessNoRevision = errors.New("paperless listed a document without a readable modification time, so a later change of its original is not imported")

// errPaperlessStillFailing reports that an original whose download failed has
// not come since. A poll that asks for it again and fails reports that
// failure; every other poll reports this, from the poll in which the
// download failed until a sweep through all tagged documents has ended
// without a failed download (PaperlessFailing), while the cursor still
// remembers such an original. So the source does not show itself ready
// between the polls that ask for the original, but this fails no poll: a
// poll whose only failure it is returns its work as a partial poll.
var errPaperlessStillFailing = errors.New("a paperless original whose download failed has not been downloaded since; it is asked for again")

// paperlessFileLimit bounds one original download.
const paperlessFileLimit = 10 << 20

// A poll makes at most paperlessPollDownloads original downloads and holds at
// most paperlessPollBytes of originals: at most three of the largest size. It
// serves the newest documents and the sweep in turn. The pass that goes first
// gets at most paperlessFirstDownloads of them and paperlessFirstBytes, so it
// cannot hold back the other, which gets the rest. Each share has room for an
// original of the largest size. When its share or its time cuts the first
// pass short, it also gets what the second leaves.
const (
	paperlessPollDownloads  = 10
	paperlessPollBytes      = 30 << 20
	paperlessFirstDownloads = 5
	paperlessFirstBytes     = 15 << 20
)

// paperlessRequestTimeout bounds one request to Paperless.
const paperlessRequestTimeout = 15 * time.Second

// paperlessRequestReserve is how much of the poll's time must be left to
// start another request: time for one request, and time for the worker to
// store what the poll holds.
const paperlessRequestReserve = paperlessRequestTimeout + 5*time.Second

// paperlessFirstReserve is how much of the poll's time must be left for the
// pass that goes first to read its list: a list as slow as the request
// timeout still leaves the request reserve for a download after it. Its
// further downloads need as much, so that the other pass keeps the time of
// one request for its list.
const paperlessFirstReserve = paperlessRequestReserve + paperlessRequestTimeout

// paperlessMemory bounds each document list of a cursor. With all three
// lists full, a cursor stays below the 4000 bytes its column allows.
const paperlessMemory = 50

// paperlessPageLimit is the last page the sweep reads. A sweep that gets
// there starts over, as one does that has been through all tagged documents.
const paperlessPageLimit = 10000

// paperlessReportSweeps is what a poll sets PaperlessUnrevised to when it
// lists a document without a revision, and PaperlessFailing to when an
// original download fails: the end of the sweep in which that happened and
// the end of the next one, which lists the document again while it is
// tagged.
const paperlessReportSweeps = 2

// Imported reports which of keys the source has imported. A nil Imported
// reports none.
type Imported func(keys []string) (map[string]bool, error)

type paperlessDocument struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Name  string `json:"original_file_name"`
	// Modified is the time of the document's last change as Paperless lists
	// it. Only the document's key reads it: a value in another form leaves
	// the key without a revision instead of failing the list.
	Modified json.RawMessage `json:"modified"`
}

// Paperless reads the originals of documents with the configured tag. Each
// poll looks at the ten newest tagged documents, so a new document arrives
// soon, and continues the sweep through all tagged documents page by page,
// which also finds a document tagged after newer ones were imported; with a
// Paperless that lists slowly, a poll may leave either to the next one.
// Documents the source has imported or rejected are not downloaded again
// until they change; passed ones wait for the next sweep, and the sweep does
// not move past an original that the worker could not store
// (RetryPaperless).
//
// The newest documents and the sweep take turns going first
// (PaperlessSweepFirst), also after a poll that fails as a whole, so neither
// can hold back the other for longer than a poll. A poll makes at most ten
// downloads holding at most 30 MiB. The pass that goes first gets at most
// five of them and 15 MiB. It reads its list while there is time for a list
// as slow as the request timeout and a download after it, which it makes, and
// makes further downloads only while the other pass keeps the time of one
// request for its list. The other pass gets what it leaves, but it does not
// list when the limits cut the first pass short and too little time is left
// for a list as slow as the slowest of the poll and a download after it; the
// first pass gets that time. So each pass downloads in its turn, however
// slowly Paperless lists within the request timeout; when a late start, a
// slow look-up of the source's imports or a gone sweep page takes the time of
// that download, or the poll starts with too little time for any request, the
// poll reports errPaperlessNoTime. A second pass that runs out of time reports
// nothing: it goes first in the next poll. The poll returns the
// originals in the order of their download, in which the worker stores them:
// while the storage quota has room for only some, the pass that went first
// gets it first. A poll starts no request close to its deadline but returns
// what it holds; a page that this cuts short is continued by the next poll.
//
// A failed list or download ends neither the poll nor the other pass, and a
// failed original is asked for again by the next poll, its sweep page staying
// the sweep's page until then. The cursor remembers the failed originals
// (PaperlessFailed). Each pass asks for them after its other originals, the
// one that failed longest ago first, and one remembered from an earlier poll
// no longer holds its sweep page: the sweep leaves the page once its other
// originals are handled and tries the original again in its next round, and
// the newest documents ask for it with each of their passes while it is one
// of them. So an original that keeps failing holds back neither the documents
// after it nor the sweep. Until a sweep has ended without a failed download,
// every poll reports such an original while the cursor remembers it
// (errPaperlessStillFailing), so the source does not show itself ready
// between the polls that ask for it. A failed original can use up the first
// pass's time or downloads, and a large one its bytes; whenever the limits
// cut its pass short, the first pass also gets what the poll has left after
// the second, the newest documents newest first and the sweep in the order
// of its page.
//
// A failure to look up the source's imports ends the poll's requests. The
// poll returns its first failure, as a PartialError with the candidates and
// cursor of the work it completed (a candidate, or a sweep page finished or
// restarted, but not a sweep through a single page that starts over only
// past originals that keep failing), or else with the cursor it started
// from, bound to its instance, in which a poll that asked Paperless for
// anything has handed the turn on and which remembers the failed originals.
// The sweep leaves a page only once each document it lists was looked up and
// handled, so a page whose lookup failed stays the sweep's page.
//
// A candidate's key names the document, the instance it was read from and
// the document's revision, "<id>/<instance digest>/<revision>": ids of
// another instance name other documents, so only receipts of the current
// instance count as imports, and a document changed since its import has a
// new revision, so it is downloaded again (see paperlessKey).
func Paperless(ctx context.Context, c Config, cursor Cursor, imported Imported) ([]Candidate, Cursor, error) {
	// A cursor that an earlier poll returned may hold that poll's sweep move.
	cursor.sweepHold = nil
	if err := c.Validate(); err != nil {
		return nil, cursor, err
	}
	u, err := url.Parse(c.PaperlessURL)
	if err != nil || u.Host == "" {
		return nil, cursor, errors.New("paperless not configured")
	}
	transport := &http.Transport{Proxy: nil, TLSClientConfig: c.TLS(u.Hostname()), ResponseHeaderTimeout: 8 * time.Second, MaxConnsPerHost: 1, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: paperlessRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("document input redirects refused") }}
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
	// left is the time left of the poll, if it has a deadline. The deadline is
	// read anew each time.
	left := func() (time.Duration, bool) {
		deadline, ok := ctx.Deadline()
		return time.Until(deadline), ok
	}
	// late reports whether less than reserve of the poll's time is left to
	// start another request.
	late := func(reserve time.Duration) bool {
		d, ok := left()
		return ok && d < reserve
	}
	// slowest is the longest that a list of this poll took, failed or not.
	var slowest time.Duration
	list := func(query string) ([]paperlessDocument, bool, error) {
		before, timed := left()
		raw, _, e := get("/api/documents/?page_size=10&"+query+"&tags__id__all="+strconv.Itoa(c.PaperlessTag), 1<<20)
		if after, ok := left(); timed && ok {
			slowest = max(slowest, before-after)
		}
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
	next.PaperlessPassed = slices.Clone(cursor.PaperlessPassed)
	next.PaperlessFailed = slices.Clone(cursor.PaperlessFailed)
	instance := paperlessInstance(u)
	next.bindPaperless(instance)
	if next.Page < 1 || next.Page > paperlessPageLimit {
		// No sweep yet, or one past the page limit: it starts over before the
		// newest documents add to the passed ones.
		next.restartPaperlessSweep()
	}
	// kept is the cursor of a poll that fails as a whole: the one it started
	// from, bound to its instance as the next poll would bind it, with the
	// turn handed on once the poll asks Paperless for anything and with the
	// originals whose download failed remembered.
	kept := next
	kept.PaperlessRejected = slices.Clone(next.PaperlessRejected)
	kept.PaperlessPassed = slices.Clone(next.PaperlessPassed)
	out := []Candidate{}
	seen := map[int64]bool{}
	// failed holds the documents whose download failed in this poll: neither
	// pass asks for them again before the next poll, and a page that lists one
	// is not complete unless its download failed in an earlier poll too.
	failed := map[int64]bool{}
	// failedBefore numbers the documents whose download failed in an earlier
	// poll, from 1 for the one that failed longest ago.
	failedBefore := map[int64]int{}
	for i, id := range next.PaperlessFailed {
		failedBefore[id] = i + 1
	}
	var failure error
	// unrevised reports whether a list of this poll named a document without
	// a revision, failing whether an original download of this poll failed or
	// the limits kept it from asking again for one that failed before.
	unrevised, failing := false, false
	// moved reports whether the sweep finished or restarted a page.
	moved := false
	downloads := 0
	var held int64
	// fetch downloads the originals of items new to the source, in order,
	// while the poll has room within maxDownloads and maxBytes and reserve of
	// its time is left; the poll's first download needs only the request
	// reserve. Originals whose download failed in an earlier poll go last, the
	// one that failed longest ago first, so that one which keeps failing holds
	// back neither the other originals nor another such one. fetch reports
	// whether every item is handled: imported, rejected, passed or downloaded,
	// or failed in an earlier poll; and whether these limits cut it short. A
	// failed download is noted and skipped.
	fetch := func(items []paperlessDocument, maxDownloads int, maxBytes int64, reserve time.Duration) (complete, cut bool, err error) {
		keys := make([]string, len(items))
		for i, item := range items {
			keys[i] = paperlessKey(item, instance)
			if _, ok := paperlessRevision(item); !ok {
				// Also when it was imported: its later changes are not
				// noticed. The source reports it until a sweep through all
				// tagged documents has listed none.
				unrevised = true
				next.PaperlessUnrevised = paperlessReportSweeps
			}
		}
		known := map[string]bool{}
		if imported != nil && len(keys) > 0 {
			if known, err = imported(keys); err != nil {
				return false, false, err
			}
		}
		order := make([]int, len(items))
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(failedBefore[items[a].ID], failedBefore[items[b].ID]) })
		complete = true
		for _, i := range order {
			item := items[i]
			// An original whose download failed in an earlier poll no longer
			// holds the sweep's page, whether it fails again or the poll does
			// not get to it: the sweep tries it again in its next round.
			holds := failedBefore[item.ID] == 0
			if failed[item.ID] {
				if holds {
					complete = false
				}
				continue
			}
			if seen[item.ID] || known[keys[i]] || slices.Contains(next.PaperlessRejected, paperlessRejection(keys[i])) || slices.Contains(next.PaperlessPassed, item.ID) {
				continue
			}
			need := reserve
			if downloads == 0 {
				// The pass whose turn it is makes this download whatever time
				// its list took within the request timeout.
				need = paperlessRequestReserve
			}
			if cut || downloads >= maxDownloads || held+paperlessFileLimit > maxBytes || late(need) {
				cut = true
				if holds {
					complete = false
				} else {
					// An original that failed before and was not asked for
					// again is still reported.
					failing = true
					next.PaperlessFailing = paperlessReportSweeps
				}
				continue
			}
			seen[item.ID] = true
			downloads++
			body, header, e := get("/api/documents/"+strconv.FormatInt(item.ID, 10)+"/download/?original=true", paperlessFileLimit)
			if e == nil || errors.Is(e, errPaperlessTooLarge) || errors.Is(e, errPaperlessNotFound) {
				// The original came, or Paperless gave a verdict on it.
				next.PaperlessFailed = forgetPaperless(next.PaperlessFailed, item.ID)
			}
			switch {
			case errors.Is(e, errPaperlessTooLarge):
				// It can never be imported: report it once, then skip it. The
				// rest of the page still imports.
				out = append(out, Candidate{Key: keys[i], Rejected: "paperless document exceeds the file size limit"})
				next.RejectPaperless(keys[i])
				continue
			case errors.Is(e, errPaperlessNotFound):
				// Listed, but its original is missing, for example because the
				// document was deleted after the list. The next sweep tries it
				// again.
				out = append(out, Candidate{Key: keys[i], Rejected: "paperless document original not found"})
				next.PassPaperless(keys[i])
				continue
			case e != nil:
				// Not a verdict on this document: the next poll asks for it
				// again, and the rest of the list still downloads.
				failed[item.ID] = true
				if holds {
					complete = false
				}
				next.PaperlessFailed = failPaperless(next.PaperlessFailed, item.ID)
				failing = true
				next.PaperlessFailing = paperlessReportSweeps
				if failure == nil {
					failure = e
				}
				continue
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
		return complete, cut, nil
	}
	// finish returns the poll's result with its first failure, if any.
	finish := func() ([]Candidate, Cursor, error) {
		// What earlier polls found holds until the end of a sweep; a failed
		// original only while the cursor remembers one.
		var reports []error
		if next.PaperlessFailing > 0 && len(next.PaperlessFailed) > 0 {
			reports = append(reports, errPaperlessStillFailing)
		}
		if next.PaperlessUnrevised > 0 {
			reports = append(reports, errPaperlessNoRevision)
		}
		switch {
		case failure == nil && len(reports) > 0:
			// The poll's work stands, also when it made none.
			return out, next, &PartialError{Err: errors.Join(reports...)}
		case failure == nil:
			return out, next, nil
		case len(out) > 0 || moved:
			return out, next, &PartialError{Err: failure}
		default:
			kept.PaperlessFailed = next.PaperlessFailed
			// The poll moves no sweep, so its cursor keeps no end of one, but
			// it keeps what the poll found.
			if unrevised {
				kept.PaperlessUnrevised = paperlessReportSweeps
			}
			if failing {
				kept.PaperlessFailing = paperlessReportSweeps
			}
			return nil, kept, failure
		}
	}
	if late(paperlessRequestReserve) {
		// Too little time for any request: the poll reports it, and the next
		// poll goes on from here, with the same pass first.
		failure = errPaperlessNoTime
		return finish()
	}
	// The next poll serves the other pass first, also after a poll that fails
	// as a whole: a failure that uses up the poll's time in the first pass
	// must not keep the other from going first.
	next.PaperlessSweepFirst = !cursor.PaperlessSweepFirst
	kept.PaperlessSweepFirst = next.PaperlessSweepFirst
	// newest holds the ten newest documents once listed, oldest first.
	var newest []paperlessDocument
	// newestPass lists the newest documents and downloads their originals
	// within the limits. It reports whether the limits cut it short.
	newestPass := func(maxDownloads int, maxBytes int64, reserve time.Duration) (bool, error) {
		if late(reserve) {
			// They could not be sure of a download after their list, so they
			// wait for the next poll without asking for it; the limits cut
			// them short.
			return true, nil
		}
		// The API filters ids only by exact value or list, so the newest
		// documents come from a descending order, not from an id bound.
		listed, _, err := list("ordering=-id")
		if err != nil {
			// The newest documents wait for the next poll.
			if failure == nil {
				failure = err
			}
			return false, nil
		}
		slices.SortFunc(listed, func(a, b paperlessDocument) int { return cmp.Compare(a.ID, b.ID) })
		newest = listed
		_, cut, err := fetch(newest, maxDownloads, maxBytes, reserve)
		return cut, err
	}
	// page and items are the sweep's page and its documents once read, and
	// pageComplete reports whether the sweep handled them all.
	page := next.Page
	var items []paperlessDocument
	var more, read, pageComplete bool
	// sweepPass reads the sweep's page and downloads its originals within the
	// limits. It reports whether the limits cut it short.
	sweepPass := func(maxDownloads int, maxBytes int64, reserve time.Duration) (bool, error) {
		if late(reserve) {
			// The sweep continues with the next poll; the limits cut it
			// short.
			return true, nil
		}
		var err error
		items, more, err = list("ordering=id&page=" + strconv.Itoa(page))
		if errors.Is(err, errPaperlessNotFound) && page > 1 {
			// Fewer tagged documents than before no longer fill this page; the
			// sweep starts over, with the next poll if the gone page used up the
			// time.
			next.restartPaperlessSweep()
			moved = true
			if late(reserve) {
				// The limits cut the sweep short before its first page.
				return true, nil
			}
			page = next.Page
			items, more, err = list("ordering=id&page=1")
		}
		if err != nil {
			// The sweep stays on its page.
			if failure == nil {
				failure = err
			}
			return false, nil
		}
		read = true
		var cut bool
		pageComplete, cut, err = fetch(items, maxDownloads, maxBytes, reserve)
		return cut, err
	}
	first, second := newestPass, sweepPass
	if cursor.PaperlessSweepFirst {
		first, second = sweepPass, newestPass
	}
	// A failure to look up the source's imports ends the poll's requests, but
	// not the work the poll completed before it.
	cut, err := first(paperlessFirstDownloads, paperlessFirstBytes, paperlessFirstReserve)
	// With no download made, only the time can have cut the first pass short:
	// it started too late for its list, or after its list too little time was
	// left for the download due in its turn. That download is the pass's
	// guarantee, so the poll reports the failure even when the other pass
	// still downloads.
	if err == nil && cut && downloads == 0 && failure == nil {
		failure = errPaperlessNoTime
	}
	// When the limits cut the first pass short and too little time is left
	// for a list as slow as the slowest of this poll and a download after it,
	// the second pass does not list: it could download nothing, and the time
	// goes to the first pass instead. It goes first in the next poll.
	if err == nil && (!cut || !late(slowest+paperlessRequestReserve)) {
		_, err = second(paperlessPollDownloads, paperlessPollBytes, paperlessRequestReserve)
	}
	// When its share or its time cut the first pass short, it also gets what
	// the poll has left after the second: a failed original can use up its
	// time or downloads, and one large original its bytes. The sweep page that
	// lists such an original can stay the sweep's page, as it does after the
	// original's first failure or while the worker cannot store it, so the
	// documents after it could otherwise wait as long. The newest documents go
	// newest first. Originals that this poll downloaded or failed to download
	// are not asked for again before the next poll.
	if err == nil && cut && !late(paperlessRequestReserve) {
		// Only a first pass that read its list has originals left to fetch.
		if cursor.PaperlessSweepFirst {
			if read {
				pageComplete, _, err = fetch(items, paperlessPollDownloads, paperlessPollBytes, paperlessRequestReserve)
			}
		} else if newest != nil {
			slices.Reverse(newest)
			_, _, err = fetch(newest, paperlessPollDownloads, paperlessPollBytes, paperlessRequestReserve)
		}
	}
	if err != nil && failure == nil {
		failure = err
	}
	// The sweep moves on only after both passes: a restart would forget the
	// passed documents, which wait for the next sweep.
	if read && pageComplete {
		// The worker may yet not store an original that the page lists; it
		// then takes this move back (RetryPaperless).
		hold := &paperlessHold{page: page, passed: slices.Clone(next.PaperlessPassed), unrevised: next.PaperlessUnrevised, failing: next.PaperlessFailing}
		for _, item := range items {
			hold.listed = append(hold.listed, item.ID)
		}
		next.sweepHold = hold
		if more && page < paperlessPageLimit {
			next.Page = page + 1
		} else {
			// The sweep has been through all tagged documents, or as far as it
			// goes. The next one starts over and tries the passed documents
			// again.
			next.restartPaperlessSweep()
			// A document listed without a revision, or a failed original, in
			// the sweep that ended is reported until the next sweep ends
			// without one.
			next.PaperlessUnrevised = max(next.PaperlessUnrevised-1, 0)
			next.PaperlessFailing = max(next.PaperlessFailing-1, 0)
		}
		// A sweep through a single page that starts over without passed
		// documents is where it was. When it finished the page only by
		// leaving originals that keep failing, which held the page before
		// they were remembered, the poll completed no work there: one that
		// only asked again for such originals fails as a whole.
		stayed := next.Page == page && len(hold.passed) == 0
		waived := slices.ContainsFunc(items, func(item paperlessDocument) bool {
			return failedBefore[item.ID] != 0 && slices.Contains(next.PaperlessFailed, item.ID)
		})
		moved = moved || !stayed || !waived
	}
	return finish()
}

// paperlessKey returns the key of a document listed by the instance with the
// digest instance. Its revision is the time of the document's last change in
// microseconds since 1970, which Paperless sets whenever it saves the
// document and when it adds a version of the original. A change of the
// document's metadata alone gives a new revision as well: its original is
// then downloaded once more and, being identical, is kept with a receipt for
// the new key. The same time in another zone gives the same revision. A
// document listed without a time of its last change in RFC 3339 form has the
// key "<id>/<instance digest>", and a later change of it is not noticed; the
// poll reports such a document (errPaperlessNoRevision).
func paperlessKey(item paperlessDocument, instance string) string {
	key := strconv.FormatInt(item.ID, 10) + "/" + instance
	if revision, ok := paperlessRevision(item); ok {
		return key + "/" + strconv.FormatInt(revision, 10)
	}
	return key
}

// paperlessRevision returns the time of the document's last change in
// microseconds since 1970, and whether the list gave that time in RFC 3339
// form.
func paperlessRevision(item paperlessDocument) (int64, bool) {
	var modified string
	if json.Unmarshal(item.Modified, &modified) != nil {
		return 0, false
	}
	at, err := time.Parse(time.RFC3339Nano, modified)
	if err != nil {
		return 0, false
	}
	return at.UnixMicro(), true
}

// paperlessRejection is the number by which a cursor remembers that the
// original key names cannot be imported: a digest of the key, so that the
// document is downloaded again once it changes, which gives it a new key.
// The first seven bytes of the digest keep the number positive and no longer
// than 17 digits.
func paperlessRejection(key string) int64 {
	sum := sha256.Sum256([]byte(key))
	var n int64
	for _, b := range sum[:7] {
		n = n<<8 | int64(b)
	}
	return n
}

// paperlessInstance identifies the Paperless instance at u by a digest of its
// normalized address: scheme, host, port and path, without credentials.
func paperlessInstance(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
	}
	address := strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port) + strings.TrimRight(u.EscapedPath(), "/")
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:16])
}

// bindPaperless ties the cursor to the Paperless instance it reads. Ids of
// another instance name other documents, so no document list is kept from a
// cursor written before instances were recorded, which may come from any
// instance; after a move to another instance the sweep also starts over.
func (c *Cursor) bindPaperless(instance string) {
	switch c.PaperlessSource {
	case instance:
	case "":
		c.PaperlessSource = instance
		c.PaperlessRejected, c.PaperlessPassed, c.PaperlessFailed = nil, nil, nil
		c.PaperlessUnrevised, c.PaperlessFailing = 0, 0
	default:
		c.PaperlessSource = instance
		c.PaperlessRejected, c.PaperlessFailed = nil, nil
		c.PaperlessUnrevised, c.PaperlessFailing = 0, 0
		c.restartPaperlessSweep()
	}
}

// restartPaperlessSweep starts the sweep over from the first page. The
// documents it passed over are tried again.
func (c *Cursor) restartPaperlessSweep() {
	c.Page, c.PaperlessPassed = 1, nil
}

// RejectPaperless remembers the Paperless original that key names as one
// that cannot be imported, so later polls neither download nor report it
// again until the document changes, which gives it a new key. The cursor
// keeps the 50 most recent rejections; an older one is reported again once
// per sweep.
func (c *Cursor) RejectPaperless(key string) {
	c.PaperlessRejected = rememberPaperless(c.PaperlessRejected, paperlessRejection(key))
}

// PassPaperless remembers the Paperless document that key names, by its id,
// as one that the sweep passes over until it has been through all tagged
// documents: one whose original was missing. The cursor keeps the 50 most
// recent; an older one is downloaded again within the same sweep.
func (c *Cursor) PassPaperless(key string) {
	id, err := strconv.ParseInt(PaperlessDocumentKey(key), 10, 64)
	if err != nil || id < 1 {
		return
	}
	c.PaperlessPassed = rememberPaperless(c.PaperlessPassed, id)
}

// paperlessHold is what a poll replaced when it moved the sweep past the
// page it read: that page, the documents it lists, the passed documents
// before the move, and PaperlessUnrevised and PaperlessFailing before an end
// of the sweep.
type paperlessHold struct {
	page      int
	listed    []int64
	passed    []int64
	unrevised int
	failing   int
}

// RetryPaperless is for a Paperless original, named by key, that the worker
// did not store because the household's storage quota had no room for it.
// Such an original gets no receipt and is remembered neither as rejected nor
// as passed, so the newest documents download it again while it is one of
// them. When the poll that returned the cursor moved the sweep past a page
// that lists it, RetryPaperless takes the move back: the sweep stays on that
// page, with the documents it passed before the move, and downloads the
// original again too; a sweep that the move ended has not ended.
func (c *Cursor) RetryPaperless(key string) {
	id, err := strconv.ParseInt(PaperlessDocumentKey(key), 10, 64)
	if err != nil || c.sweepHold == nil || !slices.Contains(c.sweepHold.listed, id) {
		return
	}
	c.Page, c.PaperlessPassed = c.sweepHold.page, c.sweepHold.passed
	c.PaperlessUnrevised, c.PaperlessFailing = c.sweepHold.unrevised, c.sweepHold.failing
	c.sweepHold = nil
}

// PaperlessDocumentKey returns the part of a Paperless key that names the
// document, "<id>" of "<id>/<instance digest>/<revision>" or of
// "<id>/<instance digest>". Import receipts of images before keys named
// their instance carry only that part.
func PaperlessDocumentKey(key string) string {
	id, _, _ := strings.Cut(key, "/")
	return id
}

// failPaperless remembers the document id as one whose original download
// failed in the latest poll: at the end of list, which keeps the
// paperlessMemory most recent entries.
func failPaperless(list []int64, id int64) []int64 {
	return rememberPaperless(forgetPaperless(list, id), id)
}

// forgetPaperless removes the document id from list.
func forgetPaperless(list []int64, id int64) []int64 {
	list = slices.DeleteFunc(list, func(n int64) bool { return n == id })
	if len(list) == 0 {
		return nil
	}
	return list
}

// rememberPaperless adds n to list, which keeps the paperlessMemory most
// recent entries.
func rememberPaperless(list []int64, n int64) []int64 {
	if slices.Contains(list, n) {
		return list
	}
	list = append(list, n)
	if extra := len(list) - paperlessMemory; extra > 0 {
		list = list[extra:]
	}
	return list
}
