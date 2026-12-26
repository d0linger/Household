package documentinput

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var imapLiteral = regexp.MustCompile(`\{([0-9]{1,9})\}$`)

// IMAP protocol tokens, such as response names, status words and item
// names, are case-insensitive (RFC 3501, section 9); the patterns and
// comparisons below fold their case, never that of quoted strings or flags.
var imapValidity = regexp.MustCompile(`(?i)\[UIDVALIDITY ([0-9]{1,20})\]`)
var imapNextUID = regexp.MustCompile(`(?i)\[UIDNEXT ([0-9]{1,20})\]`)
var imapExists = regexp.MustCompile(`(?i)^\* ([0-9]{1,10}) EXISTS$`)
var imapFetchStart = regexp.MustCompile(`(?i)^\* [0-9]{1,10} FETCH \(`)

// imapFetchName tells a FETCH response by its name, however the rest of its
// envelope is written, so that one the reader cannot split fails instead of
// passing for a status response such as EXISTS.
var imapFetchName = regexp.MustCompile(`(?i)^\*\s+(?:[0-9]+\s+)?FETCH(?:[\s(]|$)`)
var imapLiteralValue = regexp.MustCompile(`^\{[0-9]{1,9}\}`)

// errIMAPFetchMalformed reports a FETCH response the reader cannot use.
var errIMAPFetchMalformed = errors.New("IMAP fetch response malformed")

// errIMAPFetchUID reports a FETCH response with a UID item that is no UID, or
// with two different UIDs. Such a response may be about any message, the
// requested one too, so the reader can neither charge its data to a message
// nor take it for an update of another one.
var errIMAPFetchUID = errors.New("IMAP fetch response UID unreadable or conflicting")

// imapMessageLimit bounds one fetched message literal.
const imapMessageLimit = 15 << 20

// imapSessionTimeout bounds one intake session.
const imapSessionTimeout = 35 * time.Second

// imapMessageReserve is the least time a session that has moved the cursor
// must have left to start another message, or another search window: a
// message takes two commands, its size and its body, so the session also
// keeps twice its slowest command so far.
const imapMessageReserve = 5 * time.Second

// imapSearchWindow bounds one UID SEARCH: 500 UIDs of up to ten digits keep
// the "* SEARCH" line below 5.6 KiB, under the 8 KiB response line limit,
// however many messages the mailbox holds above the cursor.
const imapSearchWindow = 500

// imapSearchWindows bounds the searches of one poll that skip UID ranges
// without messages.
const imapSearchWindows = 40

// errIMAPMessageLimit reports a literal over imapMessageLimit. The reader does
// not read it, so the rest of that response stays unread and the connection
// cannot be reused. The command returns the lines read so far with it; the
// last one announced the literal.
var errIMAPMessageLimit = errors.New("IMAP message limit reached")

// errIMAPOtherMessage reports FETCH data that belongs to another message than
// the requested one, or to no message the reader can name.
var errIMAPOtherMessage = errors.New("IMAP returned data of another message")

// errIMAPUnattributedLiteral reports a literal over imapMessageLimit whose
// response does not name the requested UID and its body before the literal,
// so the reader cannot charge it to that message.
var errIMAPUnattributedLiteral = errors.New("IMAP literal over the message limit not attributable")

// errIMAPSessionTimeout reports a session that ran out of its time.
var errIMAPSessionTimeout = errors.New("IMAP session time limit reached")

type imapReader struct {
	conn     net.Conn
	reader   *bufio.Reader
	sequence int
	// session bounds the session in time by its deadline; slowest is the
	// longest that one of its commands has taken so far.
	session context.Context
	slowest time.Duration
}

// left reports how much of the session's time is left.
func (c *imapReader) left() time.Duration {
	deadline, ok := c.session.Deadline()
	if !ok {
		return math.MaxInt64
	}
	return time.Until(deadline)
}

// roomForMessage reports whether the session has time left to finish
// another message.
func (c *imapReader) roomForMessage() bool {
	return c.left() >= max(imapMessageReserve, 2*c.slowest)
}

func (c *imapReader) line() (string, error) {
	line, e := c.reader.ReadSlice('\n')
	if errors.Is(e, os.ErrDeadlineExceeded) {
		return "", errIMAPSessionTimeout
	}
	if e != nil || len(line) > 8192 {
		return "", errors.New("IMAP response line limit reached")
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"), nil
}
func (c *imapReader) command(command string) ([]string, [][]byte, error) {
	c.sequence++
	tag := fmt.Sprintf("H%04d", c.sequence)
	before := c.left()
	if _, err := io.WriteString(c.conn, tag+" "+command+"\r\n"); errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, nil, errIMAPSessionTimeout
	} else if err != nil {
		return nil, nil, errors.New("IMAP write failed")
	}
	lines := []string{}
	literals := [][]byte{}
	read := 0
	for n := 0; n < 300; n++ {
		line, err := c.line()
		if err != nil {
			return nil, nil, err
		}
		read += len(line)
		if read > 18<<20 {
			return nil, nil, errors.New("IMAP response limit reached")
		}
		if strings.HasPrefix(line, tag+" ") {
			if !imapStatusOK(line[len(tag)+1:]) {
				return nil, nil, errors.New("IMAP read request rejected")
			}
			c.slowest = max(c.slowest, before-c.left())
			return lines, literals, nil
		}
		lines = append(lines, line)
		if match := imapLiteral.FindStringSubmatch(line); match != nil {
			size, err := strconv.Atoi(match[1])
			if err != nil || size < 0 || len(literals) >= 1 {
				return nil, nil, errors.New("IMAP response literal limit reached")
			}
			if size > imapMessageLimit {
				return lines, nil, errIMAPMessageLimit
			}
			body := make([]byte, size)
			if _, err = io.ReadFull(c.reader, body); errors.Is(err, os.ErrDeadlineExceeded) {
				return nil, nil, errIMAPSessionTimeout
			} else if err != nil {
				return nil, nil, errors.New("IMAP literal truncated")
			}
			read += size
			literals = append(literals, body)
		}
	}
	return nil, nil, errors.New("IMAP response count limit reached")
}

// imapHasPrefix reports whether s begins with the protocol token prefix,
// whose case IMAP does not distinguish.
func imapHasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// imapStatusOK reports whether s, a response after its tag or "*", is the
// status OK: the word OK in any case, alone or followed by a space, so that
// another word such as OKAY is no completion.
func imapStatusOK(s string) bool {
	return strings.EqualFold(s, "OK") || imapHasPrefix(s, "OK ")
}

func imapQuote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

func IMAP(ctx context.Context, c Config, cursor Cursor) ([]Candidate, Cursor, error) {
	if err := c.Validate(); err != nil {
		return nil, cursor, err
	}
	host, _, err := net.SplitHostPort(c.IMAPAddress)
	if err != nil {
		return nil, cursor, errors.New("IMAP not configured")
	}
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 8 * time.Second}, Config: c.TLS(host)}
	conn, err := dialer.DialContext(ctx, "tcp", c.IMAPAddress)
	if err != nil {
		return nil, cursor, errors.New("IMAP TLS connection failed")
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	session, cancel := context.WithTimeout(ctx, imapSessionTimeout)
	defer cancel()
	deadline, _ := session.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return nil, cursor, err
	}
	return imapPoll(session, conn, c, cursor)
}

// imapPoll runs one read-only intake session on an established connection,
// in the session's context ctx, whose deadline is that of the connection.
// Transport, authentication and protocol failures fail the poll and keep the
// cursor. A failure that belongs to one message (over the size limit, body
// missing, malformed MIME, over the attachment caps) becomes a Rejected
// candidate and the cursor moves past it, so one message cannot stall intake.
//
// Once the session has moved the cursor, past messages or empty UID windows,
// it starts another message or search window only with the time to finish
// it; otherwise it ends at that boundary and the next poll goes on there. A
// session that runs out of time after it moved the cursor keeps that
// progress: its timeout comes as a PartialError with the candidates and
// cursor so far. One that runs out of time before fails the poll.
func imapPoll(ctx context.Context, conn net.Conn, c Config, cursor Cursor) ([]Candidate, Cursor, error) {
	client := imapReader{conn: conn, reader: bufio.NewReaderSize(conn, 8193), session: ctx}
	greeting, err := client.line()
	if err != nil || !strings.HasPrefix(greeting, "* ") || !imapStatusOK(greeting[len("* "):]) {
		return nil, cursor, errors.New("IMAP greeting rejected")
	}
	if _, _, err = client.command("LOGIN " + imapQuote(c.IMAPUser) + " " + imapQuote(c.IMAPPassword)); err != nil {
		return nil, cursor, errors.New("IMAP authentication failed")
	}
	lines, _, err := client.command("EXAMINE " + imapQuote(c.IMAPMailbox))
	if err != nil {
		return nil, cursor, err
	}
	var validity, nextUID uint64
	exists := -1
	for _, line := range lines {
		if match := imapValidity.FindStringSubmatch(line); match != nil {
			validity, _ = strconv.ParseUint(match[1], 10, 64)
		}
		if match := imapNextUID.FindStringSubmatch(line); match != nil {
			nextUID, _ = strconv.ParseUint(match[1], 10, 64)
		}
		if match := imapExists.FindStringSubmatch(line); match != nil {
			exists, _ = strconv.Atoi(match[1])
		}
	}
	if validity == 0 {
		return nil, cursor, errors.New("IMAP UID validity required")
	}
	next := cursor
	if next.UIDValidity != validity {
		next.UIDValidity = validity
		next.LastUID = 0
	}
	if next.LastUID == ^uint64(0) {
		return nil, cursor, errors.New("IMAP UID overflow")
	}
	base := next.LastUID
	out := []Candidate{}
	// failed ends the session on err, keeping its progress after a timeout.
	failed := func(err error) ([]Candidate, Cursor, error) {
		if errors.Is(err, errIMAPSessionTimeout) && next.LastUID > base {
			return out, next, &PartialError{Err: err}
		}
		return nil, cursor, err
	}
	uids, err := client.newUIDs(&next, nextUID, exists)
	if err != nil {
		return failed(err)
	}
	if len(uids) > 3 {
		uids = uids[:3]
	}
	total := 0
	for _, uid := range uids {
		if next.LastUID > base && !client.roomForMessage() {
			// Too little time is left to finish another message: the session
			// ends at this boundary, and the next poll goes on here.
			break
		}
		want := strconv.FormatUint(uid, 10)
		messageKey := strconv.FormatUint(validity, 10) + "/" + want
		reported, sized, e := client.messageSize(want)
		if e != nil {
			return failed(e)
		}
		if !sized {
			// Expunged since the search; a retry cannot help.
			out = append(out, Candidate{Key: messageKey + "/0", Rejected: "IMAP message body or requested UID missing"})
			next.LastUID = uid
			continue
		}
		if reported > imapMessageLimit {
			// Too large to read, by its own UID: reject this message only. Its
			// body was never asked for, so the session goes on.
			out = append(out, Candidate{Key: messageKey + "/0", Rejected: "IMAP message exceeds the message size limit"})
			next.LastUID = uid
			continue
		}
		fetched, literal, e := client.command("UID FETCH " + want + " (UID BODY.PEEK[])")
		if errors.Is(e, errIMAPMessageLimit) {
			// The body is larger than the size the server reported (some
			// servers report it inexactly). Reject this message only when the
			// unread literal is its body by its response. The literal stays
			// unread, so the session ends here; the next poll continues after it.
			announced := ""
			if len(fetched) > 0 {
				announced = fetched[len(fetched)-1]
				// The responses before it obey the rules of an ordinary body: an
				// update whose UID the reader cannot read or a body of another
				// message fails the poll instead of passing as a rejection.
				if _, e := imapRequestedBody(fetched[:len(fetched)-1], nil, want); e != nil {
					return failed(e)
				}
			}
			f, ok, malformed := imapFetchOf(announced, true)
			switch {
			case malformed != nil:
				return failed(malformed)
			case ok && f.uid != "" && f.uid != want:
				return failed(errIMAPOtherMessage)
			case !ok || f.uid != want || f.body != "literal":
				return failed(errIMAPUnattributedLiteral)
			}
			out = append(out, Candidate{Key: messageKey + "/0", Rejected: "IMAP message exceeds the message size limit"})
			next.LastUID = uid
			break
		}
		if e != nil {
			return failed(e)
		}
		body, e := imapRequestedBody(fetched, literal, want)
		if e != nil {
			return failed(e)
		}
		if body == nil {
			// The server completed the FETCH without this message's body (a NIL
			// body, or the message was expunged meanwhile); a retry cannot help.
			out = append(out, Candidate{Key: messageKey + "/0", Rejected: "IMAP message body or requested UID missing"})
			next.LastUID = uid
			continue
		}
		attachments, e := messageAttachments(body)
		if e != nil {
			// A malformed message can never import; record it and move on.
			out = append(out, Candidate{Key: messageKey + "/0", Rejected: e.Error()})
			next.LastUID = uid
			continue
		}
		size := 0
		for _, a := range attachments {
			size += len(a.Bytes)
		}
		if len(attachments) > 10 || size > 30<<20 {
			// Over the batch caps on its own: reject this one message only.
			out = append(out, Candidate{Key: messageKey + "/0", Rejected: "IMAP message exceeds attachment limits"})
			next.LastUID = uid
			continue
		}
		if len(out)+len(attachments) > 10 || total+size > 30<<20 {
			// End the window at the message boundary; the next poll continues here.
			break
		}
		total += size
		for i, a := range attachments {
			a.Key = messageKey + "/" + strconv.Itoa(i+1)
			out = append(out, a)
		}
		next.LastUID = uid
	}
	return out, next, nil
}

// imapFetch is what one untagged FETCH response says about a message.
type imapFetch struct {
	uid  string // empty without a UID item
	body string // empty without a BODY[] item, else "literal", "nil" or "other"
}

// imapItem is one top-level item of an untagged FETCH response: its name,
// such as UID, RFC822.SIZE or BODY[], and its value as the response has it.
type imapItem struct {
	name, value string
}

// imapFetchItems returns the top-level items of the untagged response text,
// or fetch false for a response that is not a FETCH. A response named FETCH
// whose envelope is not "* <number> FETCH (" fails. Text is one response:
// its line, and after a literal the rest of the response that follows the
// literal's data. A value is an atom, a number, NIL, a quoted string, a
// literal or a parenthesized list. The reader never looks into a quoted
// string or a list, so what they hold, such as the flag keywords that any
// mail client may set, is never taken for an item. A response that ends
// after a literal, whose data and rest the reader did not read, ends there.
// A response the reader cannot split fails.
func imapFetchItems(text string) (items []imapItem, fetch bool, err error) {
	start := imapFetchStart.FindStringIndex(text)
	if start == nil {
		if imapFetchName.MatchString(text) {
			return nil, true, errIMAPFetchMalformed
		}
		return nil, false, nil
	}
	rest := text[start[1]:]
	for {
		rest = strings.TrimLeft(rest, " ")
		if rest == ")" {
			return items, true, nil
		}
		item, after, ok := imapFetchItem(rest)
		switch {
		case !ok:
			return nil, true, errIMAPFetchMalformed
		case after == "" && strings.HasPrefix(item.value, "{"):
			return append(items, item), true, nil
		case after == "" || after[0] != ' ' && after[0] != ')':
			return nil, true, errIMAPFetchMalformed
		}
		items = append(items, item)
		rest = after
	}
}

// imapFetchItem reads the item at the start of s, a name and its value after
// a space, and returns it with the rest of s. A name is an atom that may end
// in a section in brackets, which may hold lists and quoted strings, and then
// in a partial range in angle brackets, as in BODY[]<0>.
func imapFetchItem(s string) (item imapItem, rest string, ok bool) {
	n := strings.IndexAny(s, " ()[]{}\"<>")
	if n <= 0 {
		return item, s, false
	}
	if s[n] == '[' {
		section := imapSectionEnd(s[n:])
		if section < 0 {
			return item, s, false
		}
		n += section
		if strings.HasPrefix(s[n:], "<") {
			partial := strings.IndexByte(s[n:], '>')
			if partial < 0 {
				return item, s, false
			}
			n += partial + 1
		}
	}
	if !strings.HasPrefix(s[n:], " ") {
		return item, s, false
	}
	value, rest, ok := imapFetchValue(strings.TrimLeft(s[n:], " "))
	if !ok {
		return item, s, false
	}
	return imapItem{name: s[:n], value: value}, rest, true
}

// imapFetchValue reads the value at the start of s and returns it with the
// rest of s.
func imapFetchValue(s string) (value, rest string, ok bool) {
	n := -1
	switch {
	case s == "":
	case s[0] == '(':
		n = imapListEnd(s)
	case s[0] == '"':
		n = imapQuotedEnd(s)
	case s[0] == '{':
		if literal := imapLiteralValue.FindStringIndex(s); literal != nil {
			n = literal[1]
		}
	default:
		if n = strings.IndexAny(s, " ()"); n < 0 {
			n = len(s)
		}
	}
	if n <= 0 {
		return "", s, false
	}
	return s[:n], s[n:], true
}

// imapListEnd returns the length of the parenthesized list at the start of
// s, with the lists and quoted strings it holds, or -1 when it does not end
// in s.
func imapListEnd(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			n := imapQuotedEnd(s[i:])
			if n < 0 {
				return -1
			}
			i += n - 1
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// imapSectionEnd returns the length of the section in brackets at the start
// of s, with the quoted strings it holds, or -1 when it does not end in s.
func imapSectionEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			n := imapQuotedEnd(s[i:])
			if n < 0 {
				return -1
			}
			i += n - 1
		case ']':
			return i + 1
		}
	}
	return -1
}

// imapQuotedEnd returns the length of the quoted string at the start of s,
// in which a backslash escapes the next character, or -1 when it does not
// end in s.
func imapQuotedEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return -1
}

// imapFetchUID returns the UID that the items name, or "" when they name
// none, as an update of another message's flags may. A UID item whose value
// is no UID, which IMAP writes as a non-zero 32-bit number without leading
// zeros, and two different UIDs fail with errIMAPFetchUID: taken for no UID,
// such a response would pass for an update of another message, and a size
// request that it answers would find the message missing and move past it.
func imapFetchUID(items []imapItem) (string, error) {
	uid := ""
	for _, item := range items {
		if !strings.EqualFold(item.name, "UID") {
			continue
		}
		n, err := strconv.ParseUint(item.value, 10, 32)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != item.value || uid != "" && item.value != uid {
			return "", errIMAPFetchUID
		}
		uid = item.value
	}
	return uid, nil
}

// imapFetchOf reads one untagged response; ok is false for one that is not a
// FETCH, and err reports one the reader cannot split or whose UID it cannot
// read (see imapFetchUID). literal reports whether the reader read a literal
// for it. A body in any form other than a literal or NIL, a body named twice
// or by a partial range, and a literal that is not the body count as "other":
// this reader cannot use them.
func imapFetchOf(text string, literal bool) (f imapFetch, ok bool, err error) {
	items, ok, err := imapFetchItems(text)
	if !ok || err != nil {
		return f, ok, err
	}
	if f.uid, err = imapFetchUID(items); err != nil {
		return f, true, err
	}
	var bodies []imapItem
	for _, item := range items {
		if imapHasPrefix(item.name, "BODY[]") {
			bodies = append(bodies, item)
		}
	}
	whole := len(bodies) == 1 && strings.EqualFold(bodies[0].name, "BODY[]")
	switch {
	case len(bodies) == 0 && !literal:
	case whole && literal && strings.HasPrefix(bodies[0].value, "{"):
		f.body = "literal"
	case whole && !literal && strings.EqualFold(bodies[0].value, "NIL"):
		f.body = "nil"
	default:
		f.body = "other"
	}
	return f, true, nil
}

// imapRequestedBody returns the body of the message with UID want from the
// untagged responses of its UID FETCH, or nil when the server completed the
// FETCH without it (a NIL body, or the message was expunged meanwhile).
// Updates for other messages without a body, such as new flags, are ignored.
// A body or literal of another message, a body in a form this reader cannot
// parse, and a response whose UID it cannot read fail the poll: skipping the
// message would lose it.
func imapRequestedBody(lines []string, literals [][]byte, want string) ([]byte, error) {
	type response struct {
		text    string
		literal bool
	}
	responses := []response{}
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "* "):
			responses = append(responses, response{text: line})
		case len(responses) == 0 || !responses[len(responses)-1].literal:
			// Only a literal continues a response on the next line.
			return nil, errIMAPFetchMalformed
		default:
			responses[len(responses)-1].text += " " + line
		}
		if imapLiteral.MatchString(line) {
			responses[len(responses)-1].literal = true
		}
	}
	found := false
	for _, r := range responses {
		f, ok, err := imapFetchOf(r.text, r.literal)
		switch {
		case err != nil:
			return nil, err
		case !ok && r.literal:
			return nil, errIMAPOtherMessage
		case !ok:
			// EXISTS, EXPUNGE and other status responses.
		case f.uid != want && f.body != "":
			return nil, errIMAPOtherMessage
		case f.uid != want:
			// An update for another message, such as new flags.
		case f.body == "other":
			return nil, errors.New("IMAP message body in an unsupported form")
		case f.body == "literal":
			found = true
		}
	}
	if !found {
		return nil, nil
	}
	if len(literals) != 1 {
		return nil, errIMAPFetchMalformed
	}
	return literals[0], nil
}

// messageSize asks for the size of the message with UID want before its body
// is read, so a message over the limit is rejected by its own UID while the
// session stays in step. sized is false when no FETCH response names the
// message, for example because it was expunged since the search. Only the
// top-level items of a response count, not the keywords of a flag list.
// Updates without a size, such as new flags, are ignored, also for this
// message as long as its size comes in the same answer. A size of another
// message or of none the reader can name, a size it cannot read, sizes that
// disagree, also within one response, an answer that names this message but
// not its size, a response the reader cannot split or whose UID it cannot
// read, and any literal fail the poll: rejecting or reading on could lose a
// message.
func (c *imapReader) messageSize(want string) (size uint64, sized bool, err error) {
	lines, literals, err := c.command("UID FETCH " + want + " (UID RFC822.SIZE)")
	if errors.Is(err, errIMAPMessageLimit) || err == nil && len(literals) > 0 {
		return 0, false, errIMAPFetchMalformed
	}
	if err != nil {
		return 0, false, err
	}
	named := false
	for _, line := range lines {
		items, fetch, e := imapFetchItems(line)
		switch {
		case !fetch:
			// EXISTS, EXPUNGE and other status responses.
			continue
		case e != nil:
			return 0, false, e
		}
		uid, e := imapFetchUID(items)
		if e != nil {
			return 0, false, e
		}
		reported := false
		for _, item := range items {
			if !strings.EqualFold(item.name, "RFC822.SIZE") {
				continue
			}
			n, e := strconv.ParseUint(item.value, 10, 64)
			switch {
			case e != nil:
				return 0, false, errIMAPFetchMalformed
			case uid != want:
				return 0, false, errIMAPOtherMessage
			case sized && n != size:
				return 0, false, errIMAPFetchMalformed
			}
			size, sized, reported = n, true, true
		}
		// An update without a size, such as new flags.
		named = named || !reported && uid == want
	}
	if named && !sized {
		return 0, false, errIMAPFetchMalformed
	}
	return size, sized, nil
}

// newUIDs returns the UIDs of the first non-empty search window above
// next.LastUID. UIDs only grow, so a window that ends below the mailbox's
// next UID and holds no message stays empty for this UIDVALIDITY:
// next.LastUID moves past it, and a large or sparse mailbox makes bounded
// progress on every poll instead of exceeding the response line limit.
func (c *imapReader) newUIDs(next *Cursor, nextUID uint64, exists int) ([]uint64, error) {
	var last uint64
	switch {
	case nextUID > 0:
		last = nextUID - 1
	case exists == 0:
		return nil, nil
	default:
		// UIDNEXT is required only since RFC 3501; "*" is the largest UID in use.
		found, err := c.search("*")
		if err != nil || len(found) == 0 {
			return nil, err
		}
		last = found[len(found)-1]
	}
	last = min(last, math.MaxUint32)
	for windows := 0; next.LastUID < last && windows < imapSearchWindows; windows++ {
		if windows > 0 && !c.roomForMessage() {
			// The windows searched so far stay skipped. Without the time to
			// finish a message, another search is of no use this session:
			// the next poll searches on from here.
			return nil, nil
		}
		low := next.LastUID + 1
		high := min(low+imapSearchWindow-1, last)
		found, err := c.search(strconv.FormatUint(low, 10) + ":" + strconv.FormatUint(high, 10))
		if err != nil {
			return nil, err
		}
		found = slices.DeleteFunc(found, func(uid uint64) bool { return uid < low || uid > high })
		if len(found) > 0 {
			return found, nil
		}
		next.LastUID = high
	}
	return nil, nil
}

// search returns the sorted, distinct UIDs of one bounded UID SEARCH. A
// completed search without its untagged result is a protocol failure: read
// as an empty window, it would move the cursor past messages.
func (c *imapReader) search(set string) ([]uint64, error) {
	lines, _, err := c.command("UID SEARCH UID " + set)
	if err != nil {
		return nil, err
	}
	uids := []uint64{}
	answered := false
	for _, line := range lines {
		if !strings.EqualFold(line, "* SEARCH") && !imapHasPrefix(line, "* SEARCH ") {
			continue
		}
		answered = true
		for _, token := range strings.Fields(line[len("* SEARCH"):]) {
			uid, e := strconv.ParseUint(token, 10, 32)
			if e != nil || uid == 0 {
				return nil, errors.New("invalid IMAP UID inventory")
			}
			uids = append(uids, uid)
		}
	}
	if !answered {
		return nil, errors.New("IMAP search result missing")
	}
	slices.Sort(uids)
	return slices.Compact(uids), nil
}

func messageAttachments(raw []byte) ([]Candidate, error) {
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("invalid MIME message")
	}
	out := []Candidate{}
	parts := 0
	var visit func(mapHeader map[string][]string, body io.Reader, depth int) error
	visit = func(header map[string][]string, body io.Reader, depth int) error {
		parts++
		if depth > 6 || parts > 40 {
			return errors.New("MIME nesting or part limit reached")
		}
		get := func(k string) string {
			v := header[k]
			if len(v) > 0 {
				return v[0]
			}
			return ""
		}
		contentType := get("Content-Type")
		if contentType == "" {
			contentType = "text/plain"
		}
		media, params, e := mime.ParseMediaType(contentType)
		if e != nil {
			return errors.New("invalid MIME content type")
		}
		if strings.HasPrefix(media, "multipart/") {
			reader := multipart.NewReader(body, params["boundary"])
			for {
				part, e := reader.NextRawPart()
				if errors.Is(e, io.EOF) {
					return nil
				}
				if e != nil {
					return errors.New("invalid MIME multipart")
				}
				e = visit(part.Header, part, depth+1)
				_ = part.Close()
				if e != nil {
					return e
				}
			}
		}
		disposition, attributes, _ := mime.ParseMediaType(get("Content-Disposition"))
		name := attributes["filename"]
		if name == "" {
			name = params["name"]
		}
		if disposition != "attachment" && name == "" {
			return nil
		}
		if !slices.Contains([]string{"application/pdf", "image/jpeg", "image/png"}, media) {
			return nil
		}
		switch strings.ToLower(get("Content-Transfer-Encoding")) {
		case "base64":
			body = base64.NewDecoder(base64.StdEncoding, body)
		case "quoted-printable":
			body = quotedprintable.NewReader(body)
		case "", "7bit", "8bit", "binary":
		default:
			return errors.New("unsupported MIME transfer encoding")
		}
		data, e := io.ReadAll(io.LimitReader(body, (10<<20)+1))
		if e != nil || len(data) == 0 || len(data) > 10<<20 {
			return errors.New("MIME attachment limit reached")
		}
		if name == "" {
			name = "Mail-Anhang"
		}
		out = append(out, Candidate{Name: name, Bytes: data})
		return nil
	}
	err = visit(message.Header, message.Body, 0)
	return out, err
}
