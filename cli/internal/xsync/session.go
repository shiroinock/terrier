package xsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shiroinock/terrier/cli/internal/xapi"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
)

// errLoginRequired: X refused the refresh token, or the new one could not be saved. The person has to
// run `terrier x login` again.
var errLoginRequired = errors.New("X のログインが切れた。terrier x login をやり直す")

// session gives access tokens. The refresh token of X is single-use: every refresh returns the next
// one, and it is saved before the new access token is used.
type session struct {
	client  xapi.Client
	store   xtoken.Store
	account string
	rec     xtoken.Record
	now     func() time.Time
	// refreshed: a refresh was made in this run, so an access token that X refuses is not an old one
	refreshed bool
}

func openSession(c *xapi.Client, store xtoken.Store, account string, now func() time.Time) (*session, error) {
	rec, err := store.Load(account)
	if errors.Is(err, xtoken.ErrNotFound) || errors.Is(err, xtoken.ErrCorrupt) {
		return nil, fmt.Errorf("%w(トークンが %s に無いか、読めない)", errLoginRequired, store.Name())
	}
	if err != nil {
		return nil, err
	}
	cl := *c
	cl.ClientID = rec.ClientID
	return &session{client: cl, store: store, account: account, rec: *rec, now: now}, nil
}

// Access returns an access token that works for at least another minute.
func (s *session) Access(ctx context.Context) (string, error) {
	if s.rec.Access != "" && s.now().Add(time.Minute).Before(s.rec.ExpiresAt) {
		return s.rec.Access, nil
	}
	return s.refresh(ctx)
}

// refresh trades the refresh token for a new access token (and the next refresh token).
func (s *session) refresh(ctx context.Context) (string, error) {
	now := s.now()
	tok, err := s.client.Refresh(ctx, s.rec.Refresh)
	if err != nil {
		var xe *xapi.Error
		if errors.As(err, &xe) && (xe.Rejected() || xe.Status == 400 || xe.Status == 401) {
			return "", fmt.Errorf("%w: %v", errLoginRequired, err)
		}
		return "", err
	}
	next := s.rec
	next.Access = tok.AccessToken
	if tok.RefreshToken != "" {
		next.Refresh = tok.RefreshToken
	}
	if tok.ExpiresIn <= 0 {
		tok.ExpiresIn = 7200
	}
	next.ExpiresAt = now.Add(time.Duration(tok.ExpiresIn) * time.Second)
	// the old refresh token is dead now: the new one goes to the store before anything else
	if err := s.store.Save(s.account, next); err != nil {
		return "", fmt.Errorf("%w(新しいトークンを保存できなかった: %v)", errLoginRequired, err)
	}
	s.rec = next
	s.refreshed = true
	return next.Access, nil
}
