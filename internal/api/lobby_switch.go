package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"
)

const (
	lobbySwitchKey = "lobby_switch"
	// lobbySwitchTimeout is longer than a save of the platform settings can take.
	lobbySwitchTimeout = 2 * time.Minute
)

// switchLobby starts or stops the lobby before the policy is saved; the stored mark lets SettleLobbySwitch repair an interrupted save.
func (a *API) switchLobby(ctx context.Context, useLobby bool) (mark []byte, err error) {
	mark, err = json.Marshal(a.now().UTC())
	if err != nil {
		return nil, err
	}
	if err := a.Repo.SetSetting(ctx, lobbySwitchKey, mark); err != nil {
		return nil, err
	}
	err = a.syncLobbyServer(ctx, useLobby)
	if err != nil {
		a.finishLobbySwitch(ctx, mark, err)
		return nil, err
	}
	return mark, nil
}

// finishLobbySwitch puts the lobby back after a refused save; a nil mark stands for a save that left the lobby alone.
func (a *API) finishLobbySwitch(ctx context.Context, mark []byte, saveErr error) {
	if mark == nil {
		return
	}
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	finish := a.endLobbySwitch
	if saveErr != nil {
		finish = a.applyStoredLobby
	}
	if err := finish(ctx, mark); err != nil {
		log.Printf("api: finish the switch of the lobby; the lobby loop repeats it: %v", err)
	}
}

// applyStoredLobby brings the lobby in line with the stored policy and ends the switch of the mark.
func (a *API) applyStoredLobby(ctx context.Context, mark []byte) error {
	stored, _, err := a.readEntryPolicy(ctx)
	if err != nil {
		return err
	}
	if err := a.syncLobbyServer(ctx, stored.UseLobby); err != nil {
		return err
	}
	return a.endLobbySwitch(ctx, mark)
}

// endLobbySwitch leaves the mark of a newer switch alone.
func (a *API) endLobbySwitch(ctx context.Context, mark []byte) error {
	err := a.Repo.CompareAndSetSetting(ctx, lobbySwitchKey, mark, []byte("null"))
	if errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

// SettleLobbySwitch repairs the lobby after a save that ended between the switch and the stored policy.
func (a *API) SettleLobbySwitch(ctx context.Context) error {
	mark, err := a.Repo.GetSetting(ctx, lobbySwitchKey)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var started *time.Time
	if err := json.Unmarshal(mark, &started); err != nil {
		return err
	}
	if started == nil || a.now().Sub(*started) < lobbySwitchTimeout {
		return nil
	}
	return a.applyStoredLobby(ctx, mark)
}
