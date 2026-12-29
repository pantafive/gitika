package desktop

import (
	"context"
	"time"

	"github.com/pantafive/gitika/forge"
)

// A forge does not tell when a profile photo changed, so it is loaded anew after each start and every six hours: some
// 30 KB, for which no record of what the server last answered has to be kept. A failed load is tried again sooner.
const (
	photoInterval = 6 * time.Hour
	photoRetry    = time.Hour
)

// Photo is an account's profile photo, kept across restarts.
type Photo struct {
	Account forge.AccountID `json:"account"`
	PNG     []byte          `json:"png"`
}

// refreshPhoto loads the account's photo when it is due, apart from the poll that asks. A failure only keeps the
// photo there is.
func (s *Service) refreshPhoto(target *connectedAccount, provider Provider) {
	now := s.deps.Now()
	s.mu.Lock()
	isDue := !now.Before(target.photoDue)
	if isDue {
		target.photoDue = now.Add(photoRetry)
	}
	s.mu.Unlock()
	if !isDue {
		return
	}
	s.polls.Go(func() {
		ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
		defer cancel()
		photo, err := provider.Photo(ctx)
		if err != nil {
			s.deps.Logger.Info("profile photo not loaded", "account", target.account.ID, "error", err)
			return
		}
		s.update(func() {
			target.photo = photo
			target.photoDue = now.Add(photoInterval)
		})
		s.savePhotos()
	})
}

// savePhotos writes the photos of the accounts there are, so one removed meanwhile leaves the disk too.
func (s *Service) savePhotos() {
	s.photoSaves.Lock()
	defer s.photoSaves.Unlock()
	s.mu.Lock()
	var photos []Photo
	for _, target := range s.accounts {
		photos = append(photos, Photo{Account: target.account.ID, PNG: target.photo})
	}
	s.mu.Unlock()
	if err := s.deps.Photos.Save(photos); err != nil {
		s.deps.Logger.Warn("profile photos not saved", "error", err)
	}
}
