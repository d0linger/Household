package documentinput

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMessageAttachmentsDecodeAndRejectOversizedOrCorruptMIME(t *testing.T) {
	original := []byte("%PDF-1.4\noriginal bytes\n")
	message := "MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=HH\r\n\r\n--HH\r\nContent-Type: text/plain\r\n\r\nUntrusted text\r\n--HH\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=Receipt.pdf\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(original) + "\r\n--HH--\r\n"
	attachments, err := messageAttachments([]byte(message))
	if err != nil || len(attachments) != 1 || string(attachments[0].Bytes) != string(original) {
		t.Fatal(attachments, err)
	}
	if _, err = messageAttachments([]byte("not a valid MIME header\n")); err == nil {
		t.Fatal("corrupt MIME accepted")
	}
	giant := strings.Replace(message, base64.StdEncoding.EncodeToString(original), base64.StdEncoding.EncodeToString(make([]byte, (10<<20)+1)), 1)
	if _, err = messageAttachments([]byte(giant)); err == nil {
		t.Fatal("oversized attachment accepted")
	}
}

func TestMessageAttachmentsKeepRawNamesForDisplayNameCleaning(t *testing.T) {
	t.Parallel()
	// RFC 2231 percent-encoding lets any sender put NUL into a filename, and
	// mime.ParseMediaType passes it through. The adapter reports the raw name;
	// the worker stores only DisplayName's cleaned form.
	original := []byte("%PDF-1.4\nnamed original\n")
	message := "MIME-Version: 1.0\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename*=utf-8''evil%00name.pdf\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(original)
	attachments, err := messageAttachments([]byte(message))
	if err != nil || len(attachments) != 1 || attachments[0].Name != "evil\x00name.pdf" || string(attachments[0].Bytes) != string(original) {
		t.Fatalf("attachments=%q err=%v", attachments, err)
	}
	if got := DisplayName(attachments[0].Name); got != "evilname.pdf" {
		t.Fatalf("cleaned name %q", got)
	}
}

func TestInputConfigurationRequiresTLSAndExplicitScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    Config
	}{
		{"relative folder", Config{WatchDir: "../mail"}}, {"incomplete IMAP", Config{IMAPAddress: "example.test:993"}},
		{"HTTP Paperless", Config{PaperlessURL: "http://example.test", PaperlessToken: "token", PaperlessTag: 1}},
		{"unscoped Paperless", Config{PaperlessURL: "https://example.test", PaperlessToken: "token"}},
		{"credential newline", Config{PaperlessToken: "token\r\ninjected"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.c.Validate() == nil {
				t.Fatal("unsafe input configuration accepted")
			}
		})
	}
	if (Config{}).Validate() != nil {
		t.Fatal("default integrations must remain disabled")
	}
}

// pipeIMAP is a scripted read-only IMAP4rev1 server for one session over
// net.Pipe. Like a real server, it answers a UID SEARCH with every matching
// UID on one line, however long that line gets.
type pipeIMAP struct {
	validity uint32
	nextUID  uint32 // 0 leaves UIDNEXT out of the EXAMINE response
	exists   int    // negative leaves EXISTS out
	uids     []uint32
	// fetched replaces the untagged FETCH data of a UID; "" sends none.
	fetched map[uint32]string
	// sizes replaces the untagged data of a UID's size request; "" sends
	// none. Without it the server reports the size of the message it holds.
	sizes map[uint32]string
	// cut names a UID whose FETCH sends half a literal, then hangs up.
	cut uint32
	// silentSearch completes UID SEARCH without the untagged SEARCH line.
	silentSearch bool
	// lower writes every protocol token of the replies it builds in lower
	// case, which RFC 3501 allows; message data stays as it is.
	lower bool
	// greeting replaces the greeting line; "" keeps "* OK scripted IMAP ready".
	greeting string
	// completion replaces "OK fetched" after the tag of each UID FETCH reply.
	completion string
	// clock, when set, is the session's context: each command takes what
	// cost says of its time, and once that is used up the server stops
	// answering, so the client's next read times out.
	clock    *pollClock
	cost     func(command string) time.Duration
	client   net.Conn
	commands []string
}

func pipeMail(uid uint32) string {
	n := strconv.FormatUint(uint64(uid), 10)
	return "MIME-Version: 1.0\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=uid-" + n + ".pdf\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\nmessage "+n+"\n")) + "\r\n"
}

// poll runs imapPoll against the server and returns the commands it saw.
func (s *pipeIMAP) poll(t *testing.T, cursor Cursor) ([]Candidate, Cursor, []string, error) {
	t.Helper()
	return s.pollWithin(t, t.Context(), cursor)
}

// timed starts a session clock with left of its time, which passes only as
// the server charges each command what cost says.
func (s *pipeIMAP) timed(t *testing.T, left time.Duration, cost func(command string) time.Duration) *pollClock {
	s.clock, s.cost = &pollClock{Context: t.Context(), left: left}, cost
	return s.clock
}

// charge spends d of the clock's time and returns what is left.
func (c *pollClock) charge(d time.Duration) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.left -= d
	return c.left
}

// pollWithin runs poll in the session context ctx.
func (s *pipeIMAP) pollWithin(t *testing.T, ctx context.Context, cursor Cursor) ([]Candidate, Cursor, []string, error) {
	t.Helper()
	s.commands = nil
	client, server := net.Pipe()
	s.client = client
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serve(server)
	}()
	if err := client.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	cfg := Config{IMAPAddress: "imap.test:993", IMAPUser: "reader", IMAPPassword: "pipe-test-password", IMAPMailbox: "Household"}
	rows, next, err := imapPoll(ctx, client, cfg, cursor)
	_ = client.Close()
	<-done
	return rows, next, s.commands, err
}

func (s *pipeIMAP) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	greeting := "* OK scripted IMAP ready"
	if s.greeting != "" {
		greeting = s.greeting
	}
	if _, err := io.WriteString(conn, s.tokens(greeting+"\r\n")); err != nil {
		return
	}
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		tag, command, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		s.commands = append(s.commands, command)
		if s.clock != nil && s.clock.charge(s.cost(command)) < 0 {
			// The session's time is used up: the client's read times out, as
			// with a server that does not answer in time.
			_ = s.client.SetDeadline(time.Now().Add(-time.Second))
			continue
		}
		reply := tag + " BAD read-only test server\r\n"
		switch {
		case strings.HasPrefix(command, "LOGIN "):
			reply = tag + " OK logged in\r\n"
		case strings.HasPrefix(command, "EXAMINE "):
			reply = fmt.Sprintf("* OK [UIDVALIDITY %d] stable\r\n", s.validity)
			if s.exists >= 0 {
				reply = fmt.Sprintf("* %d EXISTS\r\n", s.exists) + reply
			}
			if s.nextUID > 0 {
				reply += fmt.Sprintf("* OK [UIDNEXT %d] predicted\r\n", s.nextUID)
			}
			reply += tag + " OK [READ-ONLY] examined\r\n"
		case strings.HasPrefix(command, "UID SEARCH UID "):
			if found, ok := s.search(strings.TrimPrefix(command, "UID SEARCH UID ")); ok {
				reply = "* SEARCH" + found + "\r\n" + tag + " OK searched\r\n"
				if s.silentSearch {
					reply = tag + " OK searched\r\n"
				}
			}
		case strings.HasPrefix(command, "UID FETCH ") && strings.HasSuffix(command, " (UID RFC822.SIZE)"):
			uid, parseErr := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(command, "UID FETCH "), " (UID RFC822.SIZE)"), 10, 32)
			if parseErr != nil {
				break
			}
			data, replaced := s.sizes[uint32(uid)]
			if sequence := slices.Index(s.uids, uint32(uid)) + 1; !replaced && sequence > 0 {
				data = fmt.Sprintf("* %d FETCH (UID %d RFC822.SIZE %d)\r\n", sequence, uid, len(pipeMail(uint32(uid))))
			}
			reply = data + tag + " " + s.fetchCompletion() + "\r\n"
		case strings.HasPrefix(command, "UID FETCH ") && strings.HasSuffix(command, " (UID BODY.PEEK[])"):
			uid, parseErr := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(command, "UID FETCH "), " (UID BODY.PEEK[])"), 10, 32)
			if parseErr != nil {
				break
			}
			if s.cut != 0 && uint32(uid) == s.cut {
				_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID %d BODY[] {100}\r\n%%PDF", uid)
				return
			}
			data, replaced := s.fetched[uint32(uid)]
			if sequence := slices.Index(s.uids, uint32(uid)) + 1; !replaced && sequence > 0 {
				body := pipeMail(uint32(uid))
				data = s.tokens(fmt.Sprintf("* %d FETCH (UID %d BODY[] {%d}\r\n", sequence, uid, len(body))) + body + ")\r\n"
			}
			// The body is message data: only the tagged reply is built here.
			reply = data + s.tokens(tag+" "+s.fetchCompletion()+"\r\n")
			if _, err = io.WriteString(conn, reply); err != nil {
				return
			}
			continue
		}
		if _, err = io.WriteString(conn, s.tokens(reply)); err != nil {
			return
		}
	}
}

// fetchCompletion returns what follows the tag of a UID FETCH reply.
func (s *pipeIMAP) fetchCompletion() string {
	if s.completion != "" {
		return s.completion
	}
	return "OK fetched"
}

// tokens returns reply with its protocol tokens in lower case when the
// server is set to write them so.
func (s *pipeIMAP) tokens(reply string) string {
	if !s.lower {
		return reply
	}
	return strings.NewReplacer("OK", "ok", "FETCH", "fetch", "UIDVALIDITY", "uidvalidity", "UIDNEXT", "uidnext", "UID ", "uid ",
		"RFC822.SIZE", "rfc822.size", "BODY[]", "body[]", "SEARCH", "search", "EXISTS", "exists", "READ-ONLY", "read-only").Replace(reply)
}

// search answers "a:b", "a" or "*" (the largest UID in use) like RFC 3501
// 9: a range covers the same UIDs in either order.
func (s *pipeIMAP) search(set string) (string, bool) {
	largest := uint32(0)
	if len(s.uids) > 0 {
		largest = s.uids[len(s.uids)-1]
	}
	parse := func(part string) (uint32, bool) {
		if part == "*" {
			return largest, true
		}
		number, err := strconv.ParseUint(part, 10, 32)
		return uint32(number), err == nil && number > 0
	}
	first, last, isRange := strings.Cut(set, ":")
	low, ok := parse(first)
	high := low
	if isRange && ok {
		high, ok = parse(last)
	}
	if !ok {
		return "", false
	}
	if low > high {
		low, high = high, low
	}
	var found strings.Builder
	for _, uid := range s.uids {
		if uid >= low && uid <= high {
			found.WriteString(" " + strconv.FormatUint(uint64(uid), 10))
		}
	}
	return found.String(), true
}

func pipeUIDs(first, last uint32) []uint32 {
	uids := make([]uint32, 0, last-first+1)
	for uid := first; uid <= last; uid++ {
		uids = append(uids, uid)
	}
	return uids
}

func candidateKeys(rows []Candidate) []string {
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		key := row.Key
		if row.Rejected != "" {
			key += " rejected: " + row.Rejected
		}
		keys = append(keys, key)
	}
	return keys
}

func searches(commands []string) []string {
	return slices.DeleteFunc(slices.Clone(commands), func(command string) bool { return !strings.HasPrefix(command, "UID SEARCH ") })
}

// One UID SEARCH over 3,000 messages answers on a ~14 KiB line, over the 8 KiB
// response line limit, so intake on an existing mailbox never started
// (A-N07.3, G033). Searches stay within bounded UID windows instead.
func TestIMAPPollSearchesBoundedUIDWindows(t *testing.T) {
	t.Parallel()
	server := &pipeIMAP{validity: 9, nextUID: 3001, exists: 3000, uids: pipeUIDs(1, 3000)}
	// A new UIDVALIDITY restarts the mailbox from the first UID.
	rows, cursor, commands, err := server.poll(t, Cursor{UIDValidity: 8, LastUID: 2999})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/1/1", "9/2/1", "9/3/1"}) || cursor.UIDValidity != 9 || cursor.LastUID != 3 {
		t.Fatalf("first poll rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	if string(rows[0].Bytes) != "%PDF-1.4\nmessage 1\n" || rows[0].Name != "uid-1.pdf" {
		t.Fatalf("first attachment %q %q", rows[0].Name, rows[0].Bytes)
	}
	if got := searches(commands); !slices.Equal(got, []string{"UID SEARCH UID 1:500"}) {
		t.Fatalf("searches %q", got)
	}
	rows, cursor, commands, err = server.poll(t, cursor)
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/4/1", "9/5/1", "9/6/1"}) || cursor.LastUID != 6 || !slices.Equal(searches(commands), []string{"UID SEARCH UID 4:503"}) {
		t.Fatalf("next poll rows=%q cursor=%+v searches=%q err=%v", candidateKeys(rows), cursor, searches(commands), err)
	}
	rows, cursor, commands, err = server.poll(t, Cursor{UIDValidity: 9, LastUID: 2998})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/2999/1", "9/3000/1"}) || cursor.LastUID != 3000 || !slices.Equal(searches(commands), []string{"UID SEARCH UID 2999:3000"}) {
		t.Fatalf("last window rows=%q cursor=%+v searches=%q err=%v", candidateKeys(rows), cursor, searches(commands), err)
	}
	rows, cursor, commands, err = server.poll(t, cursor)
	if err != nil || len(rows) != 0 || cursor.LastUID != 3000 || len(searches(commands)) != 0 {
		t.Fatalf("caught-up poll rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
	}
}

func TestIMAPPollMovesPastEmptyUIDWindows(t *testing.T) {
	t.Parallel()
	sparse := &pipeIMAP{validity: 9, nextUID: 1701, exists: 2, uids: []uint32{2, 1700}}
	rows, cursor, commands, err := sparse.poll(t, Cursor{UIDValidity: 9, LastUID: 2})
	want := []string{"UID SEARCH UID 3:502", "UID SEARCH UID 503:1002", "UID SEARCH UID 1003:1502", "UID SEARCH UID 1503:1700"}
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/1700/1"}) || cursor.LastUID != 1700 || !slices.Equal(searches(commands), want) {
		t.Fatalf("sparse rows=%q cursor=%+v searches=%q err=%v", candidateKeys(rows), cursor, searches(commands), err)
	}
	// UIDs below UIDNEXT that hold no message never will, so the cursor keeps
	// what one poll skipped even without new messages, within a bounded number
	// of searches.
	gap := &pipeIMAP{validity: 9, nextUID: 50001, exists: 1, uids: []uint32{2}}
	rows, cursor, commands, err = gap.poll(t, Cursor{UIDValidity: 9, LastUID: 2})
	got := searches(commands)
	if err != nil || len(rows) != 0 || cursor.LastUID != 20002 || len(got) != 40 || got[0] != "UID SEARCH UID 3:502" || got[39] != "UID SEARCH UID 19503:20002" {
		t.Fatalf("gap rows=%q cursor=%+v searches=%d err=%v", candidateKeys(rows), cursor, len(got), err)
	}
	if _, cursor, commands, err = gap.poll(t, cursor); err != nil || cursor.LastUID != 40002 || searches(commands)[0] != "UID SEARCH UID 20003:20502" {
		t.Fatalf("gap continuation cursor=%+v err=%v", cursor, err)
	}
}

// RFC 2060 servers may leave UIDNEXT out; "UID SEARCH UID *" then bounds the
// windows by the largest UID in use.
func TestIMAPPollBoundsWindowsWithoutUIDNEXT(t *testing.T) {
	t.Parallel()
	legacy := &pipeIMAP{validity: 9, exists: 2, uids: []uint32{4, 9}}
	rows, cursor, commands, err := legacy.poll(t, Cursor{})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/4/1", "9/9/1"}) || cursor.LastUID != 9 || !slices.Equal(searches(commands), []string{"UID SEARCH UID *", "UID SEARCH UID 1:9"}) {
		t.Fatalf("legacy rows=%q cursor=%+v searches=%q err=%v", candidateKeys(rows), cursor, searches(commands), err)
	}
	empty := &pipeIMAP{validity: 9, exists: 0}
	rows, cursor, commands, err = empty.poll(t, Cursor{})
	if err != nil || len(rows) != 0 || cursor.UIDValidity != 9 || cursor.LastUID != 0 || len(searches(commands)) != 0 {
		t.Fatalf("empty rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
	}
}

// A message over the 15 MiB literal limit used to fail every poll with the old
// cursor, so intake stalled on it forever (A-N07.1). The reader then charged
// any oversized literal to the requested message, whatever its response
// named, so another message's data could move the cursor past it. It now asks
// for the size first: a message over the limit is rejected by its own UID
// without reading its body, and the session goes on. A message of exactly the
// limit is still read.
func TestIMAPPollRejectsAMessageOverTheLimitByItsSize(t *testing.T) {
	t.Parallel()
	server := &pipeIMAP{validity: 9, nextUID: 8, exists: 3, uids: []uint32{5, 6, 7}, sizes: map[uint32]string{
		5: fmt.Sprintf("* 1 FETCH (UID 5 RFC822.SIZE %d)\r\n", imapMessageLimit),
		6: fmt.Sprintf("* 2 FETCH (RFC822.SIZE %d UID 6)\r\n", imapMessageLimit+1),
	}}
	rows, cursor, commands, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
	want := []string{"9/5/1", "9/6/0 rejected: IMAP message exceeds the message size limit", "9/7/1"}
	if err != nil || !slices.Equal(candidateKeys(rows), want) || cursor.LastUID != 7 {
		t.Fatalf("rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
	}
	for _, uid := range []string{"5", "6", "7"} {
		if !slices.Contains(commands, "UID FETCH "+uid+" (UID RFC822.SIZE)") {
			t.Fatalf("size of %s not asked for: %q", uid, commands)
		}
	}
	if slices.Contains(commands, "UID FETCH 6 (UID BODY.PEEK[])") || !slices.Contains(commands, "UID FETCH 5 (UID BODY.PEEK[])") {
		t.Fatalf("body fetches %q", commands)
	}
	if len(rows[1].Bytes) != 0 {
		t.Fatal("rejected message carried bytes")
	}
}

// A server may report a size below the limit and then announce a larger body
// literal (some servers report RFC822.SIZE inexactly). A body literal over the
// limit is refused unread; when its response names the requested UID and its
// body, that message is rejected, the session ends there and the next poll
// continues after it. A flag update of another message before the body
// changes nothing, also now that such updates are checked on this path.
func TestIMAPPollRejectsAnOversizedMessageAndMovesOn(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"oversized body":                         fmt.Sprintf("* 2 FETCH (UID 6 BODY[] {%d}\r\n", imapMessageLimit+1),
		"after a flag update of another message": fmt.Sprintf("* 3 FETCH (UID 7 FLAGS (\\Seen))\r\n* 2 FETCH (UID 6 BODY[] {%d}\r\n", imapMessageLimit+1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 8, exists: 3, uids: []uint32{5, 6, 7}, fetched: map[uint32]string{6: data}}
			rows, cursor, commands, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
			want := []string{"9/5/1", "9/6/0 rejected: IMAP message exceeds the message size limit"}
			if err != nil || !slices.Equal(candidateKeys(rows), want) || cursor.LastUID != 6 || slices.Contains(commands, "UID FETCH 7 (UID BODY.PEEK[])") {
				t.Fatalf("rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
			}
			if len(rows[1].Bytes) != 0 {
				t.Fatal("rejected message carried bytes")
			}
			rows, cursor, _, err = server.poll(t, cursor)
			if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/7/1"}) || cursor.LastUID != 7 {
				t.Fatalf("next poll rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// A completed FETCH without the requested body (NIL body, or expunged since
// the search) cannot succeed on retry; it no longer fails the poll.
func TestIMAPPollRejectsAMissingBodyAndMovesOn(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"nil body":          "* 1 FETCH (UID 5 BODY[] NIL)\r\n",
		"nil in lower case": "* 1 FETCH (UID 5 BODY[] nil)\r\n",
		"expunged":          "",
		"flags only":        "* 1 FETCH (UID 5 FLAGS (\\Seen))\r\n",
		"expunge note":      "* 1 EXPUNGE\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, fetched: map[uint32]string{5: data}}
			rows, cursor, _, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
			want := []string{"9/5/0 rejected: IMAP message body or requested UID missing", "9/6/1"}
			if err != nil || !slices.Equal(candidateKeys(rows), want) || cursor.LastUID != 6 {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// Data for another message, or a body this reader cannot parse, means the
// session and the mailbox disagree; skipping the requested message would lose
// it for good. Such a FETCH fails the poll and keeps the cursor, as it did
// before per-message rejections. A response that names two different UIDs
// names no message the reader can charge its body to.
func TestIMAPPollFailsOnAnotherMessagesDataOrAnUnparsedBody(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"body of another UID":                   fmt.Sprintf("* 1 FETCH (UID 4 BODY[] {%d}\r\n%s)\r\n", len(pipeMail(4)), pipeMail(4)),
		"body without a UID":                    fmt.Sprintf("* 1 FETCH (BODY[] {%d}\r\n%s)\r\n", len(pipeMail(5)), pipeMail(5)),
		"body naming two UIDs":                  fmt.Sprintf("* 1 FETCH (UID 5 UID 4 BODY[] {%d}\r\n%s)\r\n", len(pipeMail(5)), pipeMail(5)),
		"oversized another UID":                 fmt.Sprintf("* 1 FETCH (UID 4 BODY[] {%d}\r\n", imapMessageLimit+1),
		"oversized without a UID":               fmt.Sprintf("* 1 FETCH (BODY[] {%d}\r\n", imapMessageLimit+1),
		"oversized naming two UIDs":             fmt.Sprintf("* 1 FETCH (UID 5 UID 4 BODY[] {%d}\r\n", imapMessageLimit+1),
		"oversized another item":                fmt.Sprintf("* 1 FETCH (UID 5 BODY[HEADER] {%d}\r\n", imapMessageLimit+1),
		"quoted body":                           "* 1 FETCH (UID 5 BODY[] \"short body\")\r\n",
		"literal of another item":               fmt.Sprintf("* 1 FETCH (UID 5 BODY[HEADER] {%d}\r\n%s)\r\n", len(pipeMail(5)), pipeMail(5)),
		"literal outside any FETCH":             fmt.Sprintf("* OK [ALERT] {%d}\r\n%s\r\n", len(pipeMail(5)), pipeMail(5)),
		"UID only among keywords":               fmt.Sprintf("* 1 FETCH (FLAGS (UID 5) BODY[] {%d}\r\n%s)\r\n", len(pipeMail(5)), pipeMail(5)),
		"oversized, UID in keywords":            fmt.Sprintf("* 1 FETCH (FLAGS (UID 5) BODY[] {%d}\r\n", imapMessageLimit+1),
		"oversized after UID NIL":               fmt.Sprintf("* 2 FETCH (UID NIL FLAGS (\\Seen))\r\n* 1 FETCH (UID 5 BODY[] {%d}\r\n", imapMessageLimit+1),
		"oversized after a body of another UID": fmt.Sprintf("* 2 FETCH (UID 4 BODY[] \"short body\")\r\n* 1 FETCH (UID 5 BODY[] {%d}\r\n", imapMessageLimit+1),
		"body inside an open list":              fmt.Sprintf("* 1 FETCH (UID 5 FLAGS (\\Seen BODY[] {%d}\r\n%s)\r\n", len(pipeMail(5)), pipeMail(5)),
		"flags beside UID NIL":                  "* 1 FETCH (UID 5 UID NIL FLAGS (\\Seen))\r\n",
		"flags beside UIDs 5 and 6":             "* 1 FETCH (UID 5 UID 6 FLAGS (\\Seen))\r\n",
		"flags with UID 0":                      "* 1 FETCH (UID 0 FLAGS (\\Seen))\r\n",
		"NIL body without its list":             "* 1 FETCH UID 5 BODY[] NIL\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, fetched: map[uint32]string{5: data}}
			start := Cursor{UIDValidity: 9, LastUID: 4}
			rows, cursor, _, err := server.poll(t, start)
			if err == nil || rows != nil || !reflect.DeepEqual(cursor, start) {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// Servers may report flag changes of other messages in any response, and of
// the requested message beside its size or body, for example when another
// client reads it. Such updates carry neither and change nothing; a size
// request failed on an update of the requested message although its size
// came with it.
func TestIMAPPollIgnoresUpdatesForOtherMessages(t *testing.T) {
	t.Parallel()
	body := pipeMail(5)
	data := "* 3 FETCH (UID 9 FLAGS (\\Seen))\r\n* 4 FETCH (FLAGS (\\Deleted))\r\n* 2 EXISTS\r\n" +
		fmt.Sprintf("* 1 FETCH (UID 5 BODY[] {%d}\r\n%s)\r\n", len(body), body) + "* 1 FETCH (UID 5 FLAGS (\\Seen))\r\n"
	size := "* 3 FETCH (UID 9 FLAGS (\\Seen))\r\n* 4 FETCH (FLAGS (\\Deleted))\r\n* 2 EXISTS\r\n* 1 FETCH (UID 5 FLAGS (\\Seen))\r\n" +
		fmt.Sprintf("* 1 FETCH (UID 5 RFC822.SIZE %d)\r\n", len(body)) + "* 1 FETCH (FLAGS (\\Seen \\Flagged) UID 5)\r\n"
	server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, fetched: map[uint32]string{5: data}, sizes: map[uint32]string{5: size}}
	rows, cursor, _, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/5/1", "9/6/1"}) || cursor.LastUID != 6 {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
	if string(rows[0].Bytes) != "%PDF-1.4\nmessage 5\n" {
		t.Fatalf("attachment %q", rows[0].Bytes)
	}
}

// Flag keywords are atoms that any mail client may set, such as RFC822.SIZE
// or UID followed by a number, and labels are quoted strings. The reader took
// them for items of the response: a second size or UID failed the poll and
// kept the cursor, so one message whose flags another client had set blocked
// the mailbox, and a keyword could be read as the message's own size. Only
// the response's top-level items count now.
func TestIMAPPollIgnoresKeywordsThatLookLikeItems(t *testing.T) {
	t.Parallel()
	body := pipeMail(5)
	size := func(items string) string {
		return fmt.Sprintf("* 1 FETCH (UID 5 RFC822.SIZE %d%s)\r\n", len(body), items)
	}
	data := func(items string) string {
		return fmt.Sprintf("* 1 FETCH (UID 5%s BODY[] {%d}\r\n%s)\r\n", items, len(body), body)
	}
	labels := ` X-GM-LABELS ("UID 6" "RFC822.SIZE 200" "BODY[] NIL")`
	imported := []string{"9/5/1", "9/6/1"}
	for name, test := range map[string]struct {
		size, data string
		rows       []string
		last       uint64
		attachment string
	}{
		"size keyword in the size reply": {size(" FLAGS (RFC822.SIZE)"), data(""), imported, 6, "%PDF-1.4\nmessage 5\n"},
		"UID keywords in the size reply": {size(" FLAGS (UID 6)"), data(""), imported, 6, "%PDF-1.4\nmessage 5\n"},
		"UID keywords in the body reply": {size(""), data(" FLAGS (UID 6)"), imported, 6, "%PDF-1.4\nmessage 5\n"},
		"size keyword in the body reply": {size(""), data(" FLAGS (RFC822.SIZE)"), imported, 6, "%PDF-1.4\nmessage 5\n"},
		"quoted labels in both replies":  {size(labels), data(labels), imported, 6, "%PDF-1.4\nmessage 5\n"},
		"UID keywords beside an oversized body": {
			size(""), fmt.Sprintf("* 1 FETCH (UID 5 FLAGS (UID 6) BODY[] {%d}\r\n", imapMessageLimit+1),
			[]string{"9/5/0 rejected: IMAP message exceeds the message size limit"}, 5, "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, fetched: map[uint32]string{5: test.data}, sizes: map[uint32]string{5: test.size}}
			rows, cursor, _, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
			if err != nil || !slices.Equal(candidateKeys(rows), test.rows) || cursor.LastUID != test.last || string(rows[0].Bytes) != test.attachment {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// imapFetchItems splits a FETCH response into its own items only: a list or
// quoted string is one value whatever it holds, the data of a literal is not
// in the text, and a response cut off after a literal ends there. A response
// it cannot split fails.
// IMAP protocol tokens are case-insensitive (RFC 3501, section 9). A size
// response with "fetch" in lower case passed for no answer, so the message
// was rejected as missing and the cursor moved past it without its body.
func TestIMAPPollReadsProtocolTokensInAnyCase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		server *pipeIMAP
	}{
		{name: "every token in lower case", server: &pipeIMAP{lower: true, validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}}},
		{name: "FETCH data in mixed case", server: &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6},
			sizes:   map[uint32]string{5: fmt.Sprintf("* 1 Fetch (Uid 5 Rfc822.Size %d)\r\n", len(pipeMail(5)))},
			fetched: map[uint32]string{5: fmt.Sprintf("* 1 fetch (uid 5 Body[] {%d}\r\n%s)\r\n", len(pipeMail(5)), pipeMail(5))}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, cursor, commands, err := tc.server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
			if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/5/1", "9/6/1"}) || cursor.LastUID != 6 {
				t.Fatalf("rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
			}
			if string(rows[0].Bytes) != "%PDF-1.4\nmessage 5\n" {
				t.Fatalf("message 5 read as %q", rows[0].Bytes)
			}
		})
	}
}

func TestIMAPFetchItemsSplitsOnlyTopLevelItems(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		text  string
		items []imapItem
		fails bool
	}{
		"lists and quoted strings": {
			text:  `* 1 FETCH (UID 5 FLAGS (\Seen $Label RFC822.SIZE (UID 6) "a) UID 7") X-NOTE "UID 8 \"(" RFC822.SIZE 100)`,
			items: []imapItem{{"UID", "5"}, {"FLAGS", `(\Seen $Label RFC822.SIZE (UID 6) "a) UID 7")`}, {"X-NOTE", `"UID 8 \"("`}, {"RFC822.SIZE", "100"}},
		},
		"the rest after a literal": {
			text:  "* 1 FETCH (BODY[] {3}  UID 5)",
			items: []imapItem{{"BODY[]", "{3}"}, {"UID", "5"}},
		},
		"sections and partial ranges": {
			text:  `* 1 FETCH (BODY[HEADER.FIELDS (FROM "X]")] NIL BODY[]<0> {3}  UID 5)`,
			items: []imapItem{{`BODY[HEADER.FIELDS (FROM "X]")]`, "NIL"}, {"BODY[]<0>", "{3}"}, {"UID", "5"}},
		},
		"cut off after a literal": {
			text:  "* 1 FETCH (UID 5 BODY[] {99}",
			items: []imapItem{{"UID", "5"}, {"BODY[]", "{99}"}},
		},
		"no items":                  {text: "* 1 FETCH ()"},
		"unclosed list":             {text: `* 1 FETCH (UID 5 FLAGS (\Seen)`, fails: true},
		"unclosed quoted string":    {text: `* 1 FETCH (UID 5 X-NOTE "a)`, fails: true},
		"a name without a value":    {text: "* 1 FETCH (UID)", fails: true},
		"text after the response":   {text: "* 1 FETCH (UID 5) UID 6", fails: true},
		"cut off without a literal": {text: "* 1 FETCH (UID 5", fails: true},
		"unclosed section":          {text: "* 1 FETCH (BODY[ {3}", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			items, fetch, err := imapFetchItems(test.text)
			if !fetch || (err != nil) != test.fails || !slices.Equal(items, test.items) {
				t.Fatalf("items=%q fetch=%v err=%v", items, fetch, err)
			}
		})
	}
	if items, fetch, err := imapFetchItems("* 2 EXISTS"); items != nil || fetch || err != nil {
		t.Fatalf("status response: items=%q fetch=%v err=%v", items, fetch, err)
	}
}

// A tagged completion or a greeting whose status word only began with OK,
// such as OKAY, counted as OK: a FETCH that such a completion ended without a
// body rejected its message as missing and moved the cursor past it. Only
// the word OK, alone or followed by a space, now completes a command or
// greets; anything else fails the poll and keeps the cursor.
func TestIMAPPollAcceptsOnlyTheStatusWordOK(t *testing.T) {
	t.Parallel()
	for name, server := range map[string]*pipeIMAP{
		"a tagged OKAY":                   {completion: "OKAY fetched", fetched: map[uint32]string{5: ""}},
		"a tagged OK without its space":   {completion: "OK[READ-ONLY] fetched"},
		"a greeting OKAY":                 {greeting: "* OKAY scripted IMAP ready"},
		"a greeting OK without its space": {greeting: "* OK[CAPABILITY IMAP4rev1] ready"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server.validity, server.nextUID, server.exists, server.uids = 9, 7, 2, []uint32{5, 6}
			start := Cursor{UIDValidity: 9, LastUID: 4}
			rows, cursor, _, err := server.poll(t, start)
			if err == nil || rows != nil || !reflect.DeepEqual(cursor, start) {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
	t.Run("the word OK alone", func(t *testing.T) {
		t.Parallel()
		server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, greeting: "* OK", completion: "OK"}
		rows, cursor, _, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
		if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/5/1", "9/6/1"}) || cursor.LastUID != 6 {
			t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
		}
	})
}

// A size request that the server completes without any FETCH for the message
// means it was expunged since the search. It is rejected like a missing body,
// and its body is not asked for.
func TestIMAPPollRejectsAMessageWithoutASize(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"expunged":            "",
		"other messages only": "* 3 FETCH (UID 9 FLAGS (\\Seen))\r\n* 2 EXPUNGE\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, sizes: map[uint32]string{5: data}}
			rows, cursor, commands, err := server.poll(t, Cursor{UIDValidity: 9, LastUID: 4})
			want := []string{"9/5/0 rejected: IMAP message body or requested UID missing", "9/6/1"}
			if err != nil || !slices.Equal(candidateKeys(rows), want) || cursor.LastUID != 6 || slices.Contains(commands, "UID FETCH 5 (UID BODY.PEEK[])") {
				t.Fatalf("rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
			}
		})
	}
}

// A size the reader cannot attribute to the requested message, or cannot
// read, fails the poll and keeps the cursor: rejecting the message on such an
// answer could lose a message that fits, and reading on could lose another.
// That includes a response with two different sizes or UIDs, or a size beside
// one it cannot read: the reader used to take the first of each, so the
// message was rejected for good by a size over the limit that the same
// response contradicted.
func TestIMAPPollFailsOnASizeItCannotAttribute(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"size of another UID":                "* 1 FETCH (UID 4 RFC822.SIZE 100)\r\n",
		"size without a UID":                 "* 1 FETCH (RFC822.SIZE 100)\r\n",
		"unreadable size":                    "* 1 FETCH (UID 5 RFC822.SIZE NIL)\r\n",
		"flags without the size":             "* 1 FETCH (UID 5 FLAGS (\\Seen))\r\n",
		"two different sizes":                "* 1 FETCH (UID 5 RFC822.SIZE 100)\r\n* 1 FETCH (UID 5 RFC822.SIZE 200)\r\n",
		"two different sizes in one":         "* 1 FETCH (UID 5 RFC822.SIZE 15728641 RFC822.SIZE 100)\r\n",
		"a size beside an unreadable one":    "* 1 FETCH (UID 5 RFC822.SIZE 15728641 RFC822.SIZE NIL)\r\n",
		"two different UIDs beside the size": "* 1 FETCH (UID 5 UID 6 RFC822.SIZE 15728641)\r\n",
		"literal in the size reply":          "* 1 FETCH (UID 5 RFC822.SIZE 3 BODY[] {3}\r\nabc)\r\n",
		"a size only among keywords":         "* 1 FETCH (UID 5 FLAGS (RFC822.SIZE 100))\r\n",
		"a UID only among keywords":          "* 1 FETCH (RFC822.SIZE 100 FLAGS (UID 5))\r\n",
		"an unclosed flag list":              "* 1 FETCH (UID 5 RFC822.SIZE 100 FLAGS (\\Seen)\r\n",
		"flags beside an unreadable UID":     "* 1 FETCH (UID 5 UID NIL FLAGS (\\Seen))\r\n",
		"flags beside two different UIDs":    "* 1 FETCH (UID 5 UID 6 FLAGS (\\Seen))\r\n",
		"flags with an unreadable UID":       "* 1 FETCH (UID NIL FLAGS (\\Seen))\r\n",
		"flags with a UID of zero":           "* 1 FETCH (UID 0 FLAGS (\\Seen))\r\n",
		"flags with a leading zero":          "* 1 FETCH (UID 05 FLAGS (\\Seen))\r\n",
		"flags with a UID over 32 bits":      "* 1 FETCH (UID 4294967301 FLAGS (\\Seen))\r\n",
		"an unreadable UID beside the size":  "* 2 FETCH (UID NIL FLAGS (\\Seen))\r\n* 1 FETCH (UID 5 RFC822.SIZE 100)\r\n",
		"a size without its list":            "* 1 FETCH UID 5 RFC822.SIZE 100\r\n",
		"a size list without its space":      "* 1 FETCH(UID 5 RFC822.SIZE 100)\r\n",
		"a FETCH without a list":             "* 1 FETCH\r\n",
		"a size without a message number":    "* FETCH (UID 5 RFC822.SIZE 100)\r\n",
		"a lower-case size without its list": "* 1 fetch uid 5 rfc822.size 100\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, sizes: map[uint32]string{5: data}}
			start := Cursor{UIDValidity: 9, LastUID: 4}
			rows, cursor, _, err := server.poll(t, start)
			if err == nil || rows != nil || !reflect.DeepEqual(cursor, start) {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// A response with a UID item that is no UID, such as UID NIL, or with two
// different UIDs was read as one without a UID, as a flag update of another
// message: a size request that it answered found the message missing, and
// the poll moved past a message it had not read. Such a response now fails
// with its own error, whatever message it is about; one without any UID item
// still names no message.
func TestIMAPFetchUIDFailsOnAValueThatIsNoUID(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		`* 4 FETCH (FLAGS (\Deleted))`:            "",
		`* 1 FETCH (UID 5 FLAGS (\Seen))`:         "5",
		`* 1 FETCH (UID 5 RFC822.SIZE 100 UID 5)`: "5",
		`* 1 FETCH (UID 4294967295)`:              "4294967295",
	} {
		items, _, err := imapFetchItems(text)
		if err != nil {
			t.Fatal(text, err)
		}
		if uid, err := imapFetchUID(items); uid != want || err != nil {
			t.Fatalf("%s: uid=%q err=%v", text, uid, err)
		}
	}
	for _, text := range []string{
		`* 1 FETCH (UID NIL)`, `* 1 FETCH (UID 5 UID 6)`, `* 1 FETCH (UID 0)`, `* 1 FETCH (UID 05)`, `* 1 FETCH (UID 4294967296)`,
		`* 1 FETCH (UID -5)`, `* 1 FETCH (UID +5)`, `* 1 FETCH (UID "5")`, `* 1 FETCH (UID (5))`,
	} {
		items, _, err := imapFetchItems(text)
		if err != nil {
			t.Fatal(text, err)
		}
		if uid, err := imapFetchUID(items); uid != "" || !errors.Is(err, errIMAPFetchUID) {
			t.Fatalf("%s: uid=%q err=%v", text, uid, err)
		}
	}
	unreadable := "* 1 FETCH (UID 5 UID NIL FLAGS (\\Seen))\r\n"
	for name, server := range map[string]*pipeIMAP{
		"size reply":     {validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, sizes: map[uint32]string{5: unreadable}},
		"body reply":     {validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, fetched: map[uint32]string{5: unreadable}},
		"oversized body": {validity: 9, nextUID: 7, exists: 2, uids: []uint32{5, 6}, fetched: map[uint32]string{5: fmt.Sprintf("* 1 FETCH (UID 5 UID NIL BODY[] {%d}\r\n", imapMessageLimit+1)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := Cursor{UIDValidity: 9, LastUID: 4}
			rows, cursor, _, err := server.poll(t, start)
			if !errors.Is(err, errIMAPFetchUID) || rows != nil || !reflect.DeepEqual(cursor, start) {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// A tagged OK without the untagged SEARCH result was read as an empty window,
// so the cursor moved past UIDs that may hold messages. A missing result is a
// protocol failure; an explicit empty "* SEARCH" still moves past the window.
func TestIMAPPollFailsWithoutASearchResult(t *testing.T) {
	t.Parallel()
	for name, server := range map[string]*pipeIMAP{
		"window":         {validity: 9, nextUID: 8, exists: 3, uids: []uint32{5, 6, 7}, silentSearch: true},
		"largest in use": {validity: 9, exists: 3, uids: []uint32{5, 6, 7}, silentSearch: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := Cursor{UIDValidity: 9, LastUID: 4}
			rows, cursor, _, err := server.poll(t, start)
			if err == nil || rows != nil || !reflect.DeepEqual(cursor, start) {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// The size probe doubled a session's commands, but its 35 seconds stayed:
// at four seconds per command, three messages made nine commands and the
// last body request ran out of time. That failed the poll, dropped the two
// completed messages and kept the old cursor, so the same latency failed
// every later poll the same way. A session that has moved the cursor starts
// another message only with time for its two commands (twice its slowest so
// far, at least five seconds) and otherwise ends at the message boundary.
func TestIMAPPollEndsAtAMessageBoundaryBeforeItsTimeRunsOut(t *testing.T) {
	t.Parallel()
	server := &pipeIMAP{validity: 9, nextUID: 8, exists: 3, uids: []uint32{5, 6, 7}}
	clock := server.timed(t, 35*time.Second, func(string) time.Duration { return 4 * time.Second })
	rows, cursor, commands, err := server.pollWithin(t, clock, Cursor{UIDValidity: 9, LastUID: 4})
	if err != nil || !slices.Equal(candidateKeys(rows), []string{"9/5/1", "9/6/1"}) || cursor.LastUID != 6 || slices.Contains(commands, "UID FETCH 7 (UID RFC822.SIZE)") {
		t.Fatalf("rows=%q cursor=%+v commands=%q err=%v", candidateKeys(rows), cursor, commands, err)
	}
}

// Search windows did the same: the windows of a sparse mailbox could use up a
// slow session, and running out of time dropped those already searched, so
// every poll searched the same ones again. A session that has moved the
// cursor past empty windows searches another only with time for a message.
func TestIMAPPollKeepsTheWindowsItSearchedBeforeItsTimeRunsOut(t *testing.T) {
	t.Parallel()
	server := &pipeIMAP{validity: 9, nextUID: 3001, exists: 1, uids: []uint32{3000}}
	clock := server.timed(t, 35*time.Second, func(string) time.Duration { return 4 * time.Second })
	rows, cursor, commands, err := server.pollWithin(t, clock, Cursor{UIDValidity: 9, LastUID: 4})
	if err != nil || len(rows) != 0 || cursor.LastUID != 2504 || len(searches(commands)) != 5 {
		t.Fatalf("rows=%q cursor=%+v searches=%q err=%v", candidateKeys(rows), cursor, searches(commands), err)
	}
}

// A message can still take longer than the time a session keeps for it. A
// session that runs out of time in a message after it completed others keeps
// them: its timeout comes with their candidates and the cursor past them, so
// the failure is recorded and the next poll goes on after them. One that runs
// out of time in its first message fails the poll as before.
func TestIMAPPollKeepsCompletedMessagesWhenItsTimeRunsOut(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		slow    string
		partial bool
		keys    []string
		last    uint64
	}{
		"in a later message":   {"UID FETCH 6 (UID BODY.PEEK[])", true, []string{"9/5/1"}, 5},
		"in the first message": {"UID FETCH 5 (UID BODY.PEEK[])", false, []string{}, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := &pipeIMAP{validity: 9, nextUID: 8, exists: 3, uids: []uint32{5, 6, 7}}
			clock := server.timed(t, 35*time.Second, func(command string) time.Duration {
				if command == test.slow {
					return 40 * time.Second
				}
				return time.Second
			})
			rows, cursor, _, err := server.pollWithin(t, clock, Cursor{UIDValidity: 9, LastUID: 4})
			if err == nil || isPartial(err) != test.partial || !slices.Equal(candidateKeys(rows), test.keys) || cursor.UIDValidity != 9 || cursor.LastUID != test.last {
				t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
			}
		})
	}
}

// Transport, authentication and protocol failures still fail the poll with
// the old cursor.
func TestIMAPPollKeepsTheCursorOnSessionFailures(t *testing.T) {
	t.Parallel()
	server := &pipeIMAP{validity: 9, nextUID: 8, exists: 3, uids: []uint32{5, 6, 7}, cut: 6}
	start := Cursor{UIDValidity: 9, LastUID: 4}
	rows, cursor, _, err := server.poll(t, start)
	if err == nil || rows != nil || !reflect.DeepEqual(cursor, start) {
		t.Fatalf("rows=%q cursor=%+v err=%v", candidateKeys(rows), cursor, err)
	}
}
