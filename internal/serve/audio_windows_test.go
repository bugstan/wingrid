package serve

import (
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/bugstan/wingrid/internal/api"
)

func audioConflict(t *testing.T, err error) {
	t.Helper()
	var status *api.StatusError
	if !errors.As(err, &status) || status.Code != http.StatusConflict {
		t.Fatalf("should return a recording conflict, got %v", err)
	}
}

func TestAudioStopRetainsRegistrationUntilFinished(t *testing.T) {
	s := &server{audio: map[int]chan struct{}{}}
	stop, finish, err := s.beginAudio(9533)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if err := s.stopAudio(9533); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stop:
	default:
		t.Fatal("stopping did not send the stop signal")
	}
	// The stop was accepted but the recording is still finishing, so the next recording cannot start yet.
	_, _, err = s.beginAudio(9533)
	audioConflict(t, err)
	finish()
	audioConflict(t, s.stopAudio(9533))
	next, finishNext, err := s.beginAudio(9533)
	if err != nil {
		t.Fatal(err)
	}
	defer finishNext()
	// The cleanup of the old recording may only remove its own registration.
	finish()
	if err := s.stopAudio(9533); err != nil {
		t.Fatal(err)
	}
	select {
	case <-next:
	default:
		t.Fatal("the registration of the new recording was removed by the cleanup of the old one")
	}
}

func TestAudioStopConcurrentRetries(t *testing.T) {
	s := &server{audio: map[int]chan struct{}{}}
	_, finish, err := s.beginAudio(9533)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.stopAudio(9533); err != nil {
				t.Errorf("repeated stops while finishing should succeed: %v", err)
			}
		})
	}
	wg.Wait()
}
