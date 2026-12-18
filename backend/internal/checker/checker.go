// Package checker runs the scheduled HTTP checks for every active monitor and
// records each outcome as a check result.
//
// It assumes a single running instance: two instances would both see the same
// monitors as due and check them twice.
package checker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

const (
	// pollInterval is how often the checker asks the database which monitors
	// are due. It sets how late a check can start, not how often a site is hit.
	pollInterval = 5 * time.Second

	// maxConcurrentChecks caps the number of checks in flight so a burst of
	// due monitors can't open an unbounded number of connections.
	maxConcurrentChecks = 20

	// maxDrainBytes is how much of a response body is read before closing it.
	// The body is never inspected; draining a little lets the connection be
	// reused, and the cap stops a huge or endless body from tying up a check.
	maxDrainBytes = 64 << 10 // 64 KiB

	// maxErrorMessageBytes caps stored error text. Error messages can include
	// text from the monitored site, which is untrusted and unbounded.
	maxErrorMessageBytes = 500

	// dbTimeout bounds each database call the checker makes.
	dbTimeout = 5 * time.Second

	// userAgent identifies Nexpulse to the sites it checks.
	userAgent = "Nexpulse-Monitor/1.0"
)

// Store is the subset of db.Querier the checker needs.
type Store interface {
	ListDueMonitors(ctx context.Context) ([]db.Monitor, error)
	CreateCheckResult(ctx context.Context, arg db.CreateCheckResultParams) (db.CheckResult, error)
}

// Checker polls for due monitors, checks them concurrently, and records the
// results.
type Checker struct {
	store  Store
	client *http.Client

	mu       sync.Mutex
	inFlight map[int64]bool // monitor IDs with a check running
	slots    chan struct{}  // semaphore bounding concurrent checks
	wg       sync.WaitGroup
}

// New returns a Checker that reads monitors from and writes results to store,
// using client for the requests. In production client must come from
// NewSafeClient so private addresses can't be reached.
func New(store Store, client *http.Client) *Checker {
	return &Checker{
		store:    store,
		client:   client,
		inFlight: map[int64]bool{},
		slots:    make(chan struct{}, maxConcurrentChecks),
	}
}

// Run checks due monitors every pollInterval until ctx is cancelled, then
// waits for in-flight checks to finish before returning.
func (c *Checker) Run(ctx context.Context) {
	defer c.wg.Wait()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		c.startDueChecks(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// startDueChecks launches a check for every due monitor that isn't already
// being checked, as long as a concurrency slot is free. Monitors skipped for
// lack of a slot are still due and get picked up on a later poll.
func (c *Checker) startDueChecks(ctx context.Context) {
	dbCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()

	monitors, err := c.store.ListDueMonitors(dbCtx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("checker: list due monitors: %v", err)
		}
		return
	}

	for _, m := range monitors {
		if !c.claim(m.ID) {
			continue
		}
		select {
		case c.slots <- struct{}{}:
		default:
			c.release(m.ID)
			return
		}

		c.wg.Add(1)
		go func(m db.Monitor) {
			defer c.wg.Done()
			defer func() { <-c.slots }()
			defer c.release(m.ID)
			c.checkAndRecord(ctx, m)
		}(m)
	}
}

// claim marks id as in flight. It returns false if a check for id is already
// running, which happens when a check outlasts pollInterval.
func (c *Checker) claim(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight[id] {
		return false
	}
	c.inFlight[id] = true
	return true
}

func (c *Checker) release(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inFlight, id)
}

// checkAndRecord checks m and stores the result. A check interrupted by
// shutdown is not recorded, since it says nothing about the site.
func (c *Checker) checkAndRecord(ctx context.Context, m db.Monitor) {
	result := c.check(ctx, m)
	if ctx.Err() != nil {
		return
	}

	dbCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	if _, err := c.store.CreateCheckResult(dbCtx, result); err != nil {
		log.Printf("checker: record result for monitor %d: %v", m.ID, err)
	}
}

// check performs one request against m and describes the outcome. It never
// returns an error: every failure is a "down" result with a message.
func (c *Checker) check(ctx context.Context, m db.Monitor) db.CreateCheckResultParams {
	startedAt := time.Now()
	result := db.CreateCheckResultParams{MonitorID: m.ID, CheckedAt: startedAt}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(m.TimeoutSeconds)*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, m.Method, m.URL, nil)
	if err != nil {
		result.ErrorMessage = errorText(fmt.Errorf("build request: %w", err))
		return result
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		result.ErrorMessage = errorText(describeRequestError(err))
		return result
	}
	defer resp.Body.Close()

	// Response time is measured to the response headers, which is what
	// "how fast did the site answer" means for an uptime check.
	elapsedMs := time.Since(startedAt).Milliseconds()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))

	result.StatusCode = pgtype.Int4{Int32: int32(resp.StatusCode), Valid: true}
	result.ResponseTimeMs = pgtype.Int4{Int32: int32(elapsedMs), Valid: true}
	result.IsUp = int32(resp.StatusCode) == m.ExpectedStatus
	if !result.IsUp {
		result.ErrorMessage = errorText(fmt.Errorf("expected status %d, got %d", m.ExpectedStatus, resp.StatusCode))
	}
	return result
}

// describeRequestError turns common client errors into short, stable messages
// and passes anything else through.
func describeRequestError(err error) error {
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return ErrBlockedAddress
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("timed out")
	default:
		return err
	}
}

// errorText converts err into a nullable, length-capped column value that is
// valid UTF-8 (Postgres rejects anything else in a TEXT column). Invalid bytes
// from the remote site are replaced first, so trimming below only ever has to
// back off a rune that the cap cut in half.
func errorText(err error) pgtype.Text {
	msg := strings.ToValidUTF8(err.Error(), "�")
	if len(msg) > maxErrorMessageBytes {
		msg = msg[:maxErrorMessageBytes]
		for !utf8.ValidString(msg) {
			msg = msg[:len(msg)-1]
		}
	}
	return pgtype.Text{String: msg, Valid: true}
}
