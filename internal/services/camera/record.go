package camera

import (
	"context"
	"time"
)

// Record copies the held video into a file for the duration. A renewal during the recording
// leaves it on the stream it started on, which closes once the recording ends.
func (s *service) Record(ctx context.Context, holdID string, duration time.Duration) (Clip, error) {
	stream, err := s.liveStream(holdID)
	if err != nil {
		return Clip{}, err
	}
	s.recording(holdID, stream, 1)
	clip, err := stream.Record(ctx, duration)
	s.recording(holdID, stream, -1)
	if err != nil {
		if ctx.Err() != nil {
			return Clip{}, ctx.Err()
		}
		return Clip{}, unavailable("record the held camera: " + err.Error())
	}
	return clip, nil
}

// recording counts a recording starting (+1) or ending (-1) on the hold's stream, and closes a
// retiring stream when its last recording ends.
func (s *service) recording(holdID string, stream Stream, delta int) {
	s.mu.Lock()
	h := s.holds[holdID]
	if h == nil {
		s.mu.Unlock()
		return
	}
	h.recordings[stream] += delta
	if h.recordings[stream] > 0 {
		s.mu.Unlock()
		return
	}
	delete(h.recordings, stream)
	retired := h.retiring[stream]
	delete(h.retiring, stream)
	s.mu.Unlock()
	if retired {
		_ = stream.Close(context.Background())
	}
}

// retireLocked marks a stream the hold no longer uses. It reports whether the caller closes it
// now; a stream with recordings running closes when the last one ends. Callers hold s.mu.
func retireLocked(h *held, old Stream) bool {
	if h.recordings[old] > 0 {
		h.retiring[old] = true
		return false
	}
	return true
}
