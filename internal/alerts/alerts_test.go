package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	for name, c := range map[string]Config{
		"http ntfy":        {NtfyURL: "http://ntfy.example.org/topic"},
		"credentials":      {WebhookURL: "https://user:pw@hook.example.org/x"},
		"smtp port":        {SMTPAddress: "mail.example.org:25", SMTPFrom: "a@example.org", SMTPTo: []string{"b@example.org"}},
		"smtp from":        {SMTPAddress: "mail.example.org:587", SMTPFrom: "nope", SMTPTo: []string{"b@example.org"}},
		"smtp recipients":  {SMTPAddress: "mail.example.org:587", SMTPFrom: "a@example.org"},
		"smtp half login":  {SMTPAddress: "mail.example.org:587", SMTPFrom: "a@example.org", SMTPTo: []string{"b@example.org"}, SMTPUser: "u"},
		"token line break": {NtfyURL: "https://ntfy.example.org/t", NtfyToken: "a\nb"},
		"hostless webhook": {WebhookURL: "https://:443/hook"},
		"hostless ntfy":    {NtfyURL: "https://:8443/topic"},
	} {
		if err := c.Validate(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	valid := Config{NtfyURL: "https://ntfy.example.org/household", WebhookURL: "https://hook.example.org/x",
		SMTPAddress: "mail.example.org:465", SMTPFrom: "household@example.org", SMTPTo: []string{"me@example.org"}, SMTPUser: "u", SMTPPassword: "p"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	if (Config{}).Enabled() || !valid.Enabled() {
		t.Fatal("Enabled")
	}
}

func TestLoad(t *testing.T) {
	secrets := map[string]string{"HOUSEHOLD_ALERT_NTFY_URL": "https://ntfy.example.org/household", "HOUSEHOLD_ALERT_NTFY_TOKEN": "tk",
		"HOUSEHOLD_ALERT_SMTP_PASSWORD": "app password"}
	secret := func(name string) (string, error) { return secrets[name], nil }
	t.Setenv("HOUSEHOLD_ALERT_SMTP_ADDRESS", " mail.example.org:587 ")
	t.Setenv("HOUSEHOLD_ALERT_SMTP_USER", "household")
	t.Setenv("HOUSEHOLD_ALERT_SMTP_FROM", "Household <household@example.org>")
	t.Setenv("HOUSEHOLD_ALERT_SMTP_TO", " me@example.org, ,Zoë <zoe@example.org> ")
	t.Setenv("HOUSEHOLD_ALERT_NAME", "")
	c, err := Load(secret)
	if err != nil {
		t.Fatal(err)
	}
	if c.NtfyURL != secrets["HOUSEHOLD_ALERT_NTFY_URL"] || c.NtfyToken != "tk" || c.WebhookURL != "" || c.SMTPPassword != "app password" ||
		c.SMTPAddress != "mail.example.org:587" || c.SMTPUser != "household" || c.Installation != "Household" ||
		strings.Join(c.SMTPTo, "|") != "me@example.org|Zoë <zoe@example.org>" {
		t.Fatalf("loaded %+v", c)
	}
	t.Setenv("HOUSEHOLD_ALERT_NAME", "Zuhause\nBcc: x")
	if _, err = Load(secret); err == nil {
		t.Fatal("a multi-line installation name was accepted")
	}
	t.Setenv("HOUSEHOLD_ALERT_NAME", "Zuhause")
	t.Setenv("HOUSEHOLD_ALERT_SMTP_TO", "")
	if _, err = Load(secret); err == nil {
		t.Fatal("SMTP without recipients was accepted")
	}
	// Otherwise valid settings, so only the unreadable secret can fail Load.
	t.Setenv("HOUSEHOLD_ALERT_SMTP_TO", "me@example.org")
	if _, err = Load(secret); err != nil {
		t.Fatalf("valid settings refused: %v", err)
	}
	errUnreadable := errors.New("unreadable secret file")
	failing := func(name string) (string, error) {
		if name == "HOUSEHOLD_ALERT_WEBHOOK_URL" {
			return "", errUnreadable
		}
		return secret(name)
	}
	if _, err = Load(failing); !errors.Is(err, errUnreadable) {
		t.Fatalf("an unreadable secret was not reported: %v", err)
	}
}

func TestSendDeliversFixedTextToHTTPChannels(t *testing.T) {
	var ntfyBody, ntfyTitle, ntfyPriority, ntfyAuth string
	var hook map[string]any
	// The channels deliver concurrently; the captures are shared with the test.
	var captured sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured.Lock()
		defer captured.Unlock()
		if r.URL.Path == "/topic" {
			ntfyBody, ntfyTitle, ntfyPriority, ntfyAuth = string(body), r.Header.Get("Title"), r.Header.Get("Priority"), r.Header.Get("Authorization")
		} else {
			_ = json.Unmarshal(body, &hook)
		}
	}))
	defer server.Close()
	sender := NewSender(Config{NtfyURL: server.URL + "/topic", NtfyToken: "tk", WebhookURL: server.URL + "/hook", Installation: "Zuhause"})
	sender.Client = server.Client()
	if err := sender.Send(context.Background(), Message{Title: "Backup failed", Body: "Code: wrong_password", Critical: true}); err != nil {
		t.Fatal(err)
	}
	captured.Lock()
	defer captured.Unlock()
	if ntfyBody != "Code: wrong_password" || ntfyTitle != "Zuhause: Backup failed" || ntfyPriority != "high" || ntfyAuth != "Bearer tk" {
		t.Fatalf("ntfy = %q %q %q %q", ntfyBody, ntfyTitle, ntfyPriority, ntfyAuth)
	}
	if hook["title"] != "Zuhause: Backup failed" || hook["critical"] != true || hook["source"] != "household" {
		t.Fatalf("webhook = %v", hook)
	}
	failing := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer failing.Close()
	sender = NewSender(Config{NtfyURL: failing.URL + "/t"})
	sender.Client = failing.Client()
	if err := sender.Send(context.Background(), Message{Title: "x", Body: "y"}); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("failing channel error = %v", err)
	}
	if err := (*Sender)(nil).Send(context.Background(), Message{}); err != nil {
		t.Fatal("nil sender must be a no-op")
	}
}

// Both HTTP deliveries must be in flight at once: each handler waits until
// the other one started. Sequential delivery fails on the bounded wait.
func TestSendDeliversChannelsConcurrently(t *testing.T) {
	started := make(chan struct{}, 2)
	both := make(chan struct{})
	go func() {
		for range 2 {
			<-started
		}
		close(both)
	}()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		select {
		case <-both:
		case <-time.After(3 * time.Second):
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	}))
	defer server.Close()
	sender := NewSender(Config{NtfyURL: server.URL + "/topic", WebhookURL: server.URL + "/hook", Installation: "Zuhause"})
	sender.Client = server.Client()
	if err := sender.Send(context.Background(), Message{Title: "Backup failed", Body: "Code: x"}); err != nil {
		t.Fatalf("channels were not delivered concurrently: %v", err)
	}
}

// ntfy decodes RFC 2047 header words; raw UTF-8 in a header is not portable.
func TestNtfyTitleIsSevenBit(t *testing.T) {
	titles := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		titles <- r.Header.Get("Title")
	}))
	defer server.Close()
	sender := NewSender(Config{NtfyURL: server.URL + "/topic", Installation: "Zuhause"})
	sender.Client = server.Client()
	if err := sender.Send(context.Background(), Message{Title: "Sicherung überfällig", Body: "Code: x"}); err != nil {
		t.Fatal(err)
	}
	title := <-titles
	for index := range len(title) {
		if title[index] > 127 {
			t.Fatalf("8-bit byte in the Title header %q", title)
		}
	}
	if decoded, err := new(mime.WordDecoder).DecodeHeader(title); err != nil || decoded != "Zuhause: Sicherung überfällig" {
		t.Fatalf("title %q decodes to %q, %v", title, decoded, err)
	}
}

func TestComposeMailFoldsAddressHeaders(t *testing.T) {
	recipients := make([]string, 0, 10)
	for index := range 10 {
		recipient := mail.Address{Name: fmt.Sprintf("Empfängerin Nummer %d", index), Address: fmt.Sprintf("person%d@example.org", index)}
		recipients = append(recipients, recipient.String())
	}
	raw, err := composeMail("Household <household@example.org>", recipients, "Backup failed", "Code: x", time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	for _, line := range strings.Split(header, "\r\n") {
		if len(line) > 76 {
			t.Fatalf("header line longer than 76 characters: %q", line)
		}
	}
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	to, err := message.Header.AddressList("To")
	if err != nil || len(to) != 10 || to[9].Name != "Empfängerin Nummer 9" || to[9].Address != "person9@example.org" {
		t.Fatalf("to = %v, %v", to, err)
	}
}

func TestComposeMailIsSevenBitAndFolded(t *testing.T) {
	sender, _ := mail.ParseAddress("Jörg Haushalt <household@example.org>")
	recipient, _ := mail.ParseAddress("Zoë <me@example.org>")
	title := "Zuhause " + strings.Repeat("ü", 30) + ": Sicherung überfällig"
	body := "Ziel: local\nGrund: wrong_password\nDetails stehen in der App unter Einstellungen → Sicherung."
	raw, err := composeMail(sender.String(), []string{recipient.String()}, title, body, time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for index, c := range raw {
		if c > 127 {
			t.Fatalf("8-bit byte at %d", index)
		}
	}
	for _, line := range strings.Split(string(raw), "\r\n") {
		if strings.Contains(line, "=?") && len(line) > 76 {
			t.Fatalf("header line with encoded words longer than 76: %q", line)
		}
	}
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	decoder := new(mime.WordDecoder)
	if subject, err := decoder.DecodeHeader(message.Header.Get("Subject")); err != nil || subject != title {
		t.Fatalf("subject = %q, %v", subject, err)
	}
	if from, err := message.Header.AddressList("From"); err != nil || from[0].Name != "Jörg Haushalt" || from[0].Address != "household@example.org" {
		t.Fatalf("from = %v, %v", from, err)
	}
	decoded, err := io.ReadAll(quotedprintable.NewReader(message.Body))
	if want := strings.ReplaceAll(body, "\n", "\r\n") + "\r\n"; err != nil || string(decoded) != want {
		t.Fatalf("body = %q, %v", decoded, err)
	}
}

// Folding never changes a header value: quoted display names keep repeated
// spaces, no quoted string is split, and unfolding gives back every value.
func TestComposeMailKeepsQuotedDisplayNames(t *testing.T) {
	sender := mail.Address{Name: "Backup  Team", Address: "alerts@example.org"}
	names := []string{"Night  Shift", "Weekend   Duty", "Ops Team  North", `Second "Desk"  Unit`, "Backup  Team  Lead"}
	recipients := make([]string, 0, len(names))
	for index, name := range names {
		recipients = append(recipients, (&mail.Address{Name: name, Address: fmt.Sprintf("ops%d@example.org", index)}).String())
	}
	title := "Zuhause:  Sicherung fehlgeschlagen"
	raw, err := composeMail(sender.String(), recipients, title, "Code: x", time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	lines := strings.Split(header, "\r\n")
	for _, line := range lines {
		if len(line) > 76 {
			t.Errorf("header line longer than 76 characters: %q", line)
		}
		if strings.Count(strings.ReplaceAll(line, `\"`, ""), `"`)%2 != 0 {
			t.Errorf("header line splits a quoted string: %q", line)
		}
	}
	if len(lines) < 5 {
		t.Fatalf("the recipient list was not folded:\n%s", header)
	}
	// RFC 5322 unfolding removes each CRLF that precedes whitespace.
	unfolded := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(header, "\r\n ", " "), "\r\n") {
		unfolded[line] = true
	}
	for _, want := range []string{"From: " + sender.String(), "To: " + strings.Join(recipients, ", "), "Subject: " + title} {
		if !unfolded[want] {
			t.Errorf("unfolding does not give back %q:\n%s", want, header)
		}
	}
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if from, err := message.Header.AddressList("From"); err != nil || len(from) != 1 || from[0].Name != sender.Name {
		t.Errorf("from = %v, %v; want the name %q", from, err, sender.Name)
	}
	to, err := message.Header.AddressList("To")
	if err != nil || len(to) != len(names) {
		t.Fatalf("to = %v, %v", to, err)
	}
	for index, name := range names {
		if to[index].Name != name {
			t.Errorf("recipient %d name = %q, want %q", index, to[index].Name, name)
		}
	}
	if subject := message.Header.Get("Subject"); subject != title {
		t.Errorf("subject = %q, want %q", subject, title)
	}
}

func TestMimeHeader(t *testing.T) {
	if got := mimeHeader("Backup ok"); got != "Backup ok" {
		t.Fatal(got)
	}
	decoder := new(mime.WordDecoder)
	for _, subject := range []string{"Sicherung überfällig\r\nBcc: x", "Haushalt " + strings.Repeat("ü", 40) + ": Sicherung überfällig"} {
		got := mimeHeader(subject)
		if !strings.HasPrefix(got, "=?UTF-8?q?") || strings.ContainsAny(got, "\r\n") {
			t.Fatalf("encoded = %q", got)
		}
		for _, word := range strings.Fields(got) {
			if len(word) > 75 {
				t.Fatalf("encoded word longer than 75 characters: %q", word)
			}
		}
		decoded, err := decoder.DecodeHeader(got)
		if want := strings.NewReplacer("\r", " ", "\n", " ").Replace(subject); err != nil || decoded != want {
			t.Fatalf("decoded = %q, %v; want %q", decoded, err, want)
		}
	}
}
