// Package documentinput implements bounded optional read-only document inputs.
package documentinput

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	WatchDir       string
	IMAPAddress    string
	IMAPUser       string
	IMAPPassword   string
	IMAPMailbox    string
	PaperlessURL   string
	PaperlessToken string
	PaperlessTag   int
	RootCAs        *x509.CertPool
}

func (c Config) Validate() error {
	if c.WatchDir != "" && !filepath.IsAbs(c.WatchDir) {
		return errors.New("document watch folder must be absolute")
	}
	if c.IMAPAddress != "" {
		host, port, err := net.SplitHostPort(c.IMAPAddress)
		p, e := strconv.Atoi(port)
		if err != nil || host == "" || e != nil || p < 1 || p > 65535 || c.IMAPUser == "" || c.IMAPPassword == "" || c.IMAPMailbox == "" {
			return errors.New("complete document IMAP TLS configuration required")
		}
	}
	if c.PaperlessURL != "" {
		u, err := url.Parse(c.PaperlessURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" || c.PaperlessToken == "" || c.PaperlessTag < 1 {
			return errors.New("document Paperless requires an HTTPS origin, token and explicit tag scope")
		}
	}
	for _, v := range []string{c.IMAPUser, c.IMAPPassword, c.IMAPMailbox, c.PaperlessToken} {
		if len(v) > 4096 || strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("invalid document input credential or mailbox")
		}
	}
	return nil
}

func (c Config) TLS(host string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: c.RootCAs}
}
func (c Config) Available(adapter string) bool {
	switch adapter {
	case "watch":
		return c.WatchDir != ""
	case "imap":
		return c.IMAPAddress != ""
	case "paperless":
		return c.PaperlessURL != ""
	}
	return false
}

type Candidate struct {
	Key   string
	Name  string
	Bytes []byte
	// Rejected names why the adapter could not turn this source item into a
	// document (for example malformed MIME or a message over the batch caps on
	// its own). Rejected items carry no bytes; the cursor still moves past them
	// so one permanently invalid item cannot halt the source.
	Rejected string
}
type Cursor struct {
	UIDValidity uint64 `json:"uid_validity"`
	LastUID     uint64 `json:"last_uid"`
	Page        int    `json:"page"`
	After       string `json:"after"`
	// Settling names the watch-inbox file that stopped the last batch because
	// it may still be written. Its settling period runs from when the worker
	// first saw it with this size and modification time, so a producer clock
	// that runs ahead cannot hold the inbox.
	Settling      string    `json:"settling,omitempty"`
	SettlingSize  int64     `json:"settling_size,omitempty"`
	SettlingMod   time.Time `json:"settling_mod,omitzero"`
	SettlingSince time.Time `json:"settling_since,omitzero"`
	// SettlingFile identifies the observed file where the platform allows it,
	// so a replacement with the same name, size and time settles anew.
	SettlingFile string `json:"settling_file,omitempty"`
	// PaperlessRejected lists recent Paperless originals that cannot be
	// imported, by a digest of their keys, so the sweep does not download
	// them again until the document changes. A list written before keys named
	// the document's revision holds document ids, which match no digest: each
	// such document is downloaded and rejected once more.
	PaperlessRejected []int64 `json:"paperless_rejected,omitempty"`
	// PaperlessPassed lists recent Paperless documents the sweep passes over
	// until it has been through all tagged documents: those whose original
	// was missing.
	PaperlessPassed []int64 `json:"paperless_passed,omitempty"`
	// PaperlessFailed lists recent Paperless documents whose original
	// download failed, by id, the one that failed longest ago first, until a
	// download of the original succeeds or ends in a verdict on it. Each pass
	// asks for them after its other originals, and one remembered from an
	// earlier poll no longer holds the sweep's page: the sweep tries it again
	// in its next round.
	PaperlessFailed []int64 `json:"paperless_failed,omitempty"`
	// PaperlessSource identifies the Paperless instance the cursor belongs
	// to, so that its document lists are cleared and the sweep starts over
	// when the source moves to another one. Import receipts name their
	// instance themselves.
	PaperlessSource string `json:"paperless_source,omitempty"`
	// PaperlessSweepFirst reports whether the next Paperless poll serves the
	// sweep before the newest documents. Each poll that asks Paperless for
	// anything hands the turn to the other pass, also one that fails as a
	// whole, so neither pass can hold back the other for longer than one
	// poll.
	PaperlessSweepFirst bool `json:"paperless_sweep_first,omitempty"`
	// PaperlessUnrevised counts the ends of sweeps through all tagged
	// documents until which each Paperless poll reports documents listed
	// without a revision (errPaperlessNoRevision): a poll that lists one sets
	// it to 2, and each end of a sweep takes 1 off. So the report holds from
	// the poll that lists such a document, whatever page the sweep reads
	// after it, until a sweep has ended without listing one, and the source
	// does not pass through ready in between.
	PaperlessUnrevised int `json:"paperless_unrevised,omitempty"`
	// PaperlessFailing counts the ends of sweeps until which each Paperless
	// poll reports an original whose download failed and that has not come
	// since (errPaperlessStillFailing), as PaperlessUnrevised does for a
	// document without a revision: a poll in which such a download fails, or
	// whose limits keep it from asking again for one, sets it to 2, and each
	// end of a sweep takes 1 off. Polls report it only while PaperlessFailed
	// remembers such an original.
	PaperlessFailing int `json:"paperless_failing,omitempty"`
	// sweepHold is what the poll that returned the cursor replaced when it
	// moved the Paperless sweep past its page, so that RetryPaperless can
	// take the move back. It is not stored with the cursor.
	sweepHold *paperlessHold
}
