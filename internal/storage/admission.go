package storage

import (
	"context"
	"sync"
)

type lakeAdmission struct {
	mu sync.Mutex

	maxReaders     int
	readers        int
	waitingReaders int
	writer         bool

	waitingWriters    int
	exclusive         bool
	waitingExclusives int
	operations        int

	closing   bool
	closeDone chan struct{}
	closeErr  error
	changed   chan struct{}
}

func (a *lakeAdmission) acquireOperation(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return nil, errEngineClosed
	}
	a.operations++
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		a.operations--
		a.notifyLocked()
		a.mu.Unlock()
	}, nil
}

func newLakeAdmission(maxReaders int) *lakeAdmission {
	if maxReaders < 1 {
		maxReaders = 1
	}
	return &lakeAdmission{
		maxReaders: maxReaders,
		closeDone:  make(chan struct{}),
		changed:    make(chan struct{}),
	}
}

func (a *lakeAdmission) notifyLocked() {
	close(a.changed)
	a.changed = make(chan struct{})
}

func (a *lakeAdmission) acquireRead(ctx context.Context) (func(), error) {
	queued := false
	defer func() {
		if !queued {
			return
		}
		a.mu.Lock()
		a.waitingReaders--
		a.notifyLocked()
		a.mu.Unlock()
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.mu.Lock()
		if a.closing {
			a.mu.Unlock()
			return nil, errEngineClosed
		}
		if !a.exclusive && !a.writer &&
			a.waitingExclusives == 0 && a.waitingWriters == 0 &&
			a.readers < a.maxReaders {
			a.readers++
			if queued {
				a.waitingReaders--
				queued = false
				a.notifyLocked()
			}
			a.mu.Unlock()
			return a.releaseRead, nil
		}
		if !queued {
			a.waitingReaders++
			queued = true
			a.notifyLocked()
		}
		changed := a.changed
		a.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

func (a *lakeAdmission) releaseRead() {
	a.mu.Lock()
	a.readers--
	a.notifyLocked()
	a.mu.Unlock()
}

func (a *lakeAdmission) acquireWrite(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return nil, errEngineClosed
	}
	a.waitingWriters++
	a.notifyLocked()
	a.mu.Unlock()

	acquired := false
	defer func() {
		if acquired {
			return
		}
		a.mu.Lock()
		a.waitingWriters--
		a.notifyLocked()
		a.mu.Unlock()
	}()

	for {
		a.mu.Lock()
		if err := ctx.Err(); err != nil {
			a.mu.Unlock()
			return nil, err
		}
		if a.closing {
			a.mu.Unlock()
			return nil, errEngineClosed
		}
		if !a.exclusive && !a.writer && a.readers == 0 && a.waitingExclusives == 0 {
			a.writer = true
			a.waitingWriters--
			a.notifyLocked()
			acquired = true
			a.mu.Unlock()
			return a.releaseWrite, nil
		}
		changed := a.changed
		a.mu.Unlock()

		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

func (a *lakeAdmission) releaseWrite() {
	a.mu.Lock()
	a.writer = false
	a.notifyLocked()
	a.mu.Unlock()
}

func (a *lakeAdmission) acquireExclusive(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return nil, errEngineClosed
	}
	a.waitingExclusives++
	a.notifyLocked()
	a.mu.Unlock()

	acquired := false
	defer func() {
		if acquired {
			return
		}
		a.mu.Lock()
		a.waitingExclusives--
		a.notifyLocked()
		a.mu.Unlock()
	}()

	for {
		a.mu.Lock()
		if err := ctx.Err(); err != nil {
			a.mu.Unlock()
			return nil, err
		}
		if a.closing {
			a.mu.Unlock()
			return nil, errEngineClosed
		}
		if a.readers == 0 && !a.writer && !a.exclusive {
			a.exclusive = true
			a.waitingExclusives--
			a.notifyLocked()
			acquired = true
			a.mu.Unlock()
			return a.releaseExclusive, nil
		}
		changed := a.changed
		a.mu.Unlock()

		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

func (a *lakeAdmission) releaseExclusive() {
	a.mu.Lock()
	a.exclusive = false
	a.notifyLocked()
	a.mu.Unlock()
}

// beginClose atomically rejects new and queued work. The returned owner waits
// for active operations to drain, performs the close, and calls finishClose.
func (a *lakeAdmission) beginClose() (owner bool) {
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return false
	}
	a.closing = true
	a.notifyLocked()
	a.mu.Unlock()
	return true
}

func (a *lakeAdmission) waitDrained() {
	for {
		a.mu.Lock()
		if a.readers == 0 && !a.writer && !a.exclusive && a.operations == 0 {
			a.mu.Unlock()
			return
		}
		changed := a.changed
		a.mu.Unlock()
		<-changed
	}
}

func (a *lakeAdmission) finishClose(err error) {
	a.mu.Lock()
	a.closeErr = err
	close(a.closeDone)
	a.mu.Unlock()
}

func (a *lakeAdmission) waitClosed() error {
	<-a.closeDone
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closeErr
}
