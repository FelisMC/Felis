package api

import (
	"context"
	"errors"
	"slices"
	"time"
)

var errNoFakeGrants = errors.New("application sign-ins are tested against Postgres")

func (f *fakeRepo) CreateOAuthGrant(context.Context, *APIToken, OAuthGrant, string, int, time.Time) error {
	return errNoFakeGrants
}

func (f *fakeRepo) RedeemOAuthCode(context.Context, OAuthRedemption, OAuthTokenHashes, time.Time) (*APIToken, time.Time, error) {
	return nil, time.Time{}, errNoFakeGrants
}

func (f *fakeRepo) RefreshOAuthGrant(context.Context, string, string, OAuthTokenHashes, time.Duration, time.Time) (*APIToken, time.Time, error) {
	return nil, time.Time{}, errNoFakeGrants
}

func (f *fakeRepo) CreateApproval(_ context.Context, q *Approval, limit int, _ time.Time) (bool, error) {
	waiting := 0
	for _, known := range f.approvals {
		if known.Key.ID != q.Key.ID || known.Status != ApprovalPending {
			continue
		}
		if known.RequestHash == q.RequestHash {
			*q = known
			return false, nil
		}
		waiting++
	}
	if waiting >= limit {
		return false, ErrApprovalLimit
	}
	f.approvals = append(f.approvals, *q)
	return true, nil
}

func (f *fakeRepo) withKey(q Approval, now time.Time) Approval {
	i := slices.IndexFunc(f.apiTokens, func(t fakeAPIToken) bool { return t.ID == q.Key.ID })
	q.Key, q.KeyLive = f.apiTokens[i].APIToken, f.apiTokens[i].live(now)
	return q
}

func (f *fakeRepo) ListApprovals(_ context.Context, userID, keyID string, _ int, now time.Time) ([]Approval, error) {
	var out []Approval
	for _, q := range f.approvals {
		if q.UserID == userID && (keyID == "" || q.Key.ID == keyID) {
			out = append(out, f.withKey(q, now))
		}
	}
	return out, nil
}

func (f *fakeRepo) approval(userID, keyID, id string) *Approval {
	for i := range f.approvals {
		if q := &f.approvals[i]; q.ID == id && q.UserID == userID && (keyID == "" || q.Key.ID == keyID) {
			return q
		}
	}
	return nil
}

func (f *fakeRepo) Approval(_ context.Context, userID, keyID, id string, now time.Time) (*Approval, error) {
	q := f.approval(userID, keyID, id)
	if q == nil {
		return nil, ErrNotFound
	}
	return new(f.withKey(*q, now)), nil
}

func (f *fakeRepo) DecideApproval(_ context.Context, userID, id string, to ApprovalStatus, now time.Time) (*Approval, error) {
	stored := f.approval(userID, "", id)
	if stored == nil {
		return nil, ErrNotFound
	}
	q := f.withKey(*stored, now)
	if q.statusAt(now) != ApprovalPending {
		return nil, ErrConflict
	}
	q.Status, q.DecidedAt = to, new(now)
	stored.Status, stored.DecidedAt, stored.BodySealed = to, q.DecidedAt, nil
	return &q, nil
}

func (f *fakeRepo) FinishApproval(_ context.Context, q *Approval) error {
	stored := f.approval(q.UserID, "", q.ID)
	stored.Status, stored.ResultStatus, stored.ResultCode = q.Status, q.ResultStatus, q.ResultCode
	return nil
}
