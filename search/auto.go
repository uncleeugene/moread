package search

import (
	"errors"
	"log"
	"sync"
	"time"

	"github.com/uncleeugene/moread/store"
)

// Searcher searches the message base.
type Searcher interface {
	Search(q string, areaID int64, limit int) ([]Hit, error)
	// Ready reports whether the index is complete.
	Ready() bool
	// Sync brings the index up to date (new mail).
	Sync() error
	// Available reports whether there is any index to search.
	Available() bool
	// Forget takes deleted messages out of the index.
	Forget(ids []int64) error
}

// Available: an open index can be searched.
func (x *Index) Available() bool { return true }

// ErrOff is returned when there is no index to search.
var ErrOff = errors.New("search is off")

// Auto searches the tosser's index when the base has one, and moread's own
// otherwise. It looks again before every search, since the tosser's index
// comes and goes with its setting: while the tosser's is there, moread's
// own is not kept up to date (its file stays, to catch up from if needed).
type Auto struct {
	st      *store.Store
	dec     Decoder
	charset string
	ownPath string // "": moread keeps no index of its own

	mu      sync.Mutex
	own     *Index
	shared  bool // as last seen, for the log
	started bool
}

// NewAuto makes the searcher. ownPath is moread's own index file, "" for
// none.
func NewAuto(st *store.Store, dec Decoder, charset, ownPath string) *Auto {
	return &Auto{st: st, dec: dec, charset: charset, ownPath: ownPath}
}

// useShared reports whether the tosser's index is there, and logs when
// that changes.
func (a *Auto) useShared() bool {
	s := a.st.SharedFTS()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.started || s != a.shared {
		switch {
		case s:
			log.Printf("search: using the tosser's index in the message base")
		case a.started:
			log.Printf("search: the tosser's index is gone; using moread's own")
		}
		a.shared, a.started = s, true
	}
	return s
}

// ownIndex opens moread's own index the first time it is needed.
func (a *Auto) ownIndex() (*Index, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.own != nil || a.ownPath == "" {
		return a.own, nil
	}
	x, err := Open(a.ownPath, a.st, a.dec, a.charset)
	if err != nil {
		return nil, err
	}
	a.own = x
	return x, nil
}

func (a *Auto) Available() bool { return a.ownPath != "" || a.st.SharedFTS() }

func (a *Auto) Ready() bool {
	if a.useShared() {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.own != nil && a.own.Ready()
}

func (a *Auto) Sync() error {
	if a.useShared() {
		return nil
	}
	own, err := a.ownIndex()
	if own == nil {
		return err
	}
	return own.Sync()
}

// Forget takes deleted messages out of moread's own index, if it is open.
// The tosser's index cannot be changed by moread; its results are joined
// with the messages, which drops the deleted ones.
func (a *Auto) Forget(ids []int64) error {
	a.mu.Lock()
	own := a.own
	a.mu.Unlock()
	if own == nil {
		return nil
	}
	return own.Forget(ids)
}

func (a *Auto) Search(q string, areaID int64, limit int) ([]Hit, error) {
	if a.useShared() {
		return searchShared(a.st, a.dec, q, areaID, limit)
	}
	own, err := a.ownIndex()
	if err != nil {
		return nil, err
	}
	if own == nil {
		return nil, ErrOff
	}
	return own.Search(q, areaID, limit)
}

// Run keeps moread's own index up to date while it is the one in use,
// until stop is closed.
func (a *Auto) Run(stop <-chan struct{}) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if err := a.Sync(); err != nil {
			log.Printf("search index: %v", err)
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// Close closes moread's own index if it was opened.
func (a *Auto) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.own != nil {
		return a.own.Close()
	}
	return nil
}
