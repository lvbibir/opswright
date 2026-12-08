package app

import (
	"errors"

	"github.com/lvbibir/opswright/internal/keychain"
)

// secretTx compensates secret writes when a later metadata save fails.
// Separate metadata and secret files are not crash-atomic together.
type secretTx struct {
	kc   *keychain.Keychain
	undo []func() error
	// changed is told after every write that took effect, so that what
	// is remembered about the store (a host's su password) is not kept
	// past a change to it.
	changed func()
}

// newSecretTx is a secretTx of this app, which forgets what it remembers
// about the store whenever one of its writes lands.
func (a *App) newSecretTx() *secretTx {
	return &secretTx{kc: a.kc, changed: func() { a.forgetToolElevates() }}
}

func (t *secretTx) landed() {
	if t.changed != nil {
		t.changed()
	}
}

// before remembers what key holds now, for rollback.
func (t *secretTx) before(key string) error {
	old, err := t.kc.Get(key)
	switch {
	case errors.Is(err, keychain.ErrNotFound):
		t.undo = append(t.undo, func() error { return t.kc.Delete(key) })
	case err != nil:
		return err
	default:
		t.undo = append(t.undo, func() error { return t.kc.Set(key, old) })
	}
	return nil
}

func (t *secretTx) set(key string, v []byte) error {
	if err := t.before(key); err != nil {
		return err
	}
	if err := t.kc.Set(key, v); err != nil {
		return err
	}
	t.landed()
	return nil
}

// setBatch captures the old values before one encrypted-store commit.
func (t *secretTx) setBatch(changes []keychain.Change) error {
	if len(changes) == 0 {
		return nil
	}
	undo := make([]keychain.Change, 0, len(changes))
	for _, change := range changes {
		old, err := t.kc.Get(change.Key)
		if err != nil && !errors.Is(err, keychain.ErrNotFound) {
			return err
		}
		undo = append(undo, keychain.Change{Key: change.Key, Value: old, Delete: errors.Is(err, keychain.ErrNotFound)})
	}
	// Include the batch in rollback even when an injected backend partially fails.
	t.undo = append(t.undo, func() error { return t.kc.Apply(undo) })
	if err := t.kc.Apply(changes); err != nil {
		return err
	}
	t.landed()
	return nil
}

func (t *secretTx) delete(key string) error {
	ok, err := t.kc.Exists(key)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := t.before(key); err != nil {
		return err
	}
	if err := t.kc.Delete(key); err != nil {
		return err
	}
	t.landed()
	return nil
}

// rollback puts every changed key back, newest first.
func (t *secretTx) rollback() error {
	var errs []error
	for i := len(t.undo) - 1; i >= 0; i-- {
		errs = append(errs, t.undo[i]())
	}
	t.undo = nil
	t.landed()
	return errors.Join(errs...)
}

// runSecretAction retries only an explicit action stopped by the locked store.
func (a *App) runSecretAction(action func() error, failed func(error)) {
	err := action()
	if errors.Is(err, keychain.ErrLocked) && !a.unlocked() {
		return
	}
	if err != nil {
		failed(err)
	}
}
