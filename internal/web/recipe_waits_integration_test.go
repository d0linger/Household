//go:build integration

package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"household/internal/recipeimport"
	"household/internal/value"

	"github.com/jackc/pgx/v5/pgxpool"
)

// recipeFetchProbe stands in for the URL fetcher and records whether a
// module change could take the gate while the page was being fetched.
type recipeFetchProbe struct {
	gate     *sync.RWMutex
	gateFree atomic.Bool
	result   recipeimport.FetchResult
}

func (p *recipeFetchProbe) Fetch(context.Context, string) (recipeimport.FetchResult, error) {
	if p.gate.TryLock() {
		p.gateFree.Store(true)
		p.gate.Unlock()
	}
	return p.result, nil
}

// Slow recipe work gives shared resources back while it waits: the URL fetch
// runs outside the module gate, and offline snapshot images return their pool
// connection before waiting for an image slot.
func TestRecipeWaitsReleaseSharedResources(t *testing.T) {
	f := newIntegrationFixture(t)
	if state := f.app.Store.States()["recipes"]; state.State != "enabled" {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "recipes", true, state.Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("URL fetch outside the module gate", func(t *testing.T) {
		body := []byte(`{"@context":"https://schema.org","@type":"Recipe","name":"Brot","recipeYield":["2 servings"],"recipeIngredient":["200 g Mehl"],"recipeInstructions":[{"@type":"HowToStep","text":"Backen"}]}`)
		canonical, err := recipeimport.CanonicalURL("https://example.com/brot")
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		probe := &recipeFetchProbe{gate: &f.app.Store.Gate, result: recipeimport.FetchResult{
			Body: body, CanonicalURL: canonical, ContentType: "application/ld+json", SHA256: hex.EncodeToString(sum[:])}}
		previous := f.app.recipeFetcher
		f.app.recipeFetcher = probe
		defer func() { f.app.recipeFetcher = previous }()
		response, raw, err := f.request(http.MethodPost, "/api/v1/recipe-imports/previews", f.token, f.app.Auth.CSRF(f.token, "session"),
			"application/json", strings.NewReader(`{"url":"https://example.com/brot","profile":"schemaorg-jsonld"}`), nil)
		if err != nil || response.StatusCode != http.StatusCreated {
			t.Fatalf("URL import preview: %v %s %v", response, raw, err)
		}
		if !probe.gateFree.Load() {
			t.Fatal("the module gate stayed held while the recipe page was fetched")
		}
	})

	t.Run("snapshot images wait for a slot without a pool connection", func(t *testing.T) {
		generation := f.app.Store.States()["recipes"].Generation
		recipe := value.UUID()
		if _, err := f.owner.Exec(f.ctx, `INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by)
 VALUES($1,$2,'recipes',$3,'recipes',$4,$5,'Brot.png','image/png',100,decode(repeat('00',32),'hex'),$6)`,
			value.UUID(), f.identity.HouseholdID, generation, recipe, value.UUID(), f.identity.UserID); err != nil {
			t.Fatal(err)
		}
		config := f.pool.Config().Copy()
		config.MaxConns, config.MinConns = 1, 0
		single, err := pgxpool.NewWithConfig(f.ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		defer single.Close()
		s := &Server{Pool: single, Cfg: f.app.Cfg, imageSlots: make(chan struct{}, 1)}
		s.imageSlots <- struct{}{} // the only image slot is busy
		base := single.Stat().AcquireCount()
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := s.recipeSnapshotImages(ctx, f.identity.HouseholdID, recipe, generation)
			done <- err
		}()
		for deadline := time.Now().Add(10 * time.Second); single.Stat().AcquireCount() == base; {
			if time.Now().After(deadline) {
				t.Fatal("snapshot images never queried the attachments")
			}
			time.Sleep(10 * time.Millisecond)
		}
		acquire, stop := context.WithTimeout(f.ctx, 3*time.Second)
		conn, err := single.Acquire(acquire)
		stop()
		if err == nil {
			conn.Release()
		}
		cancel()
		if waitErr := <-done; !errors.Is(waitErr, context.Canceled) {
			t.Errorf("slot wait ended with %v, want the canceled context", waitErr)
		}
		if err != nil {
			t.Fatalf("waiting for an image slot kept the only pool connection: %v", err)
		}
	})
}
