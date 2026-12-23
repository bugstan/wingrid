package serve

// Recording the audio of an instance (/audio, /audio-stop).

import (
	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
)

// beginAudio keeps the entry until the recording is fully finished, so that a restart right after a stop does not overlap the old request.
func (s *server) beginAudio(port int) (chan struct{}, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.audio[port] != nil {
		return nil, nil, api.Conflict(i18n.T("port %d is already recording audio", "端口 %d 已在录音"), port)
	}
	stop := make(chan struct{})
	s.audio[port] = stop
	return stop, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.audio[port] == stop {
			delete(s.audio, port)
		}
	}, nil
}

// stopAudio may be called repeatedly while the recording finishes; checking and closing under the lock sends the stop signal only once.
func (s *server) stopAudio(port int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop := s.audio[port]
	if stop == nil {
		return api.Conflict(i18n.T("port %d is not recording audio", "端口 %d 没有在录音"), port)
	}
	select {
	case <-stop:
	default:
		close(stop)
	}
	return nil
}
