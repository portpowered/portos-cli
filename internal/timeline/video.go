package timeline

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

const (
	// FrameEvent is the event each recorded video frame gets, at the arrival of the packet that
	// completed it, with its RTP timestamp ("rtp"), whether it is a keyframe ("key"), its size
	// ("bytes") and its place in the .h264 file ("n", from 0).
	FrameEvent = "frame"
	// LostEvent is a frame missing packets: it is left out of the file.
	LostEvent = "lost"
	// reorderFrames is how many frames a frame waits for its late packets (retransmissions)
	// before it is written or given up.
	reorderFrames = 10
)

// VideoStream records H264 RTP: an Annex B file of the complete frames in order, and an event
// per frame. Packets are put back in sequence order first, so late and retransmitted packets
// land in their frame rather than corrupting the next.
type VideoStream struct {
	r    *Recorder
	name string

	mu      sync.Mutex
	file    *os.File
	out     *bufio.Writer
	pending map[uint32]*videoFrame
	order   []uint32 // pending frames' timestamps, oldest first
	written int
	started bool
	err     error
}

type videoFrame struct {
	ts      uint32
	packets map[uint16]*rtp.Packet
	last    time.Time
	marker  bool
}

// Video returns the H264 video stream name, creating it on first use. A nil Recorder returns a
// nil stream, which records nothing.
func (r *Recorder) Video(name string) *VideoStream {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.video[name]; ok || r.closed {
		return v
	}
	v := &VideoStream{r: r, name: name, pending: map[uint32]*videoFrame{}}
	v.file, v.err = os.Create(r.path(name, ".h264"))
	if v.err == nil {
		v.out = bufio.NewWriterSize(v.file, 1<<18)
	}
	r.video[name] = v
	r.markLocked(name, "stream", "kind", "video", "codec", "H264")
	return v
}

// WriteRTP records one packet as it arrived.
func (v *VideoStream) WriteRTP(packet *rtp.Packet) {
	if v == nil {
		return
	}
	now := v.r.now()
	v.mu.Lock()
	f, ok := v.pending[packet.Timestamp]
	if !ok {
		f = &videoFrame{ts: packet.Timestamp, packets: map[uint16]*rtp.Packet{}}
		v.pending[packet.Timestamp] = f
		v.order = append(v.order, packet.Timestamp)
	}
	if _, dup := f.packets[packet.SequenceNumber]; !dup {
		f.packets[packet.SequenceNumber] = packet.Clone()
		f.last = now
		f.marker = f.marker || packet.Marker
	}
	var ready []*videoFrame
	for len(v.order) > reorderFrames {
		ready = append(ready, v.pending[v.order[0]])
		delete(v.pending, v.order[0])
		v.order = v.order[1:]
	}
	events := v.writeLocked(ready)
	v.mu.Unlock()
	v.mark(events)
}

type pendingEvent struct {
	at     time.Time
	name   string
	fields []any
}

func (v *VideoStream) mark(events []pendingEvent) {
	for _, e := range events {
		v.r.MarkAt(e.at, v.name, e.name, e.fields...)
	}
}

// writeLocked writes frames to the file; v.mu is held. It returns their events.
func (v *VideoStream) writeLocked(frames []*videoFrame) []pendingEvent {
	var events []pendingEvent
	for _, f := range frames {
		unit, key, complete := f.assemble()
		if !complete {
			events = append(events, pendingEvent{f.last, LostEvent, []any{"rtp", f.ts, "packets", len(f.packets)}})
			continue
		}
		v.started = v.started || key
		if !v.started || v.err != nil {
			continue
		}
		if _, v.err = v.out.Write(unit); v.err != nil {
			continue
		}
		events = append(events, pendingEvent{f.last, FrameEvent, []any{"rtp", f.ts, "key", key, "bytes", len(unit), "n", v.written}})
		v.written++
	}
	return events
}

// assemble depacketizes a frame in sequence order: its Annex B access unit, whether it is a
// keyframe, and whether it is complete (no packet missing, its last packet marked).
func (f *videoFrame) assemble() ([]byte, bool, bool) {
	seqs := make([]uint16, 0, len(f.packets))
	for s := range f.packets {
		seqs = append(seqs, s)
	}
	// Compare by signed distance, which survives the sequence number wrapping inside a frame.
	sort.Slice(seqs, func(i, j int) bool { return int16(seqs[i]-seqs[j]) < 0 }) //nolint:gosec // RTP wraps
	if !f.marker || int(seqs[len(seqs)-1]-seqs[0])+1 != len(seqs) {
		return nil, false, false
	}
	depacketizer := &codecs.H264Packet{}
	var unit []byte
	key := false
	for _, s := range seqs {
		payload := f.packets[s].Payload
		key = key || keyframe(payload)
		nal, err := depacketizer.Unmarshal(payload)
		if err != nil {
			return nil, false, false
		}
		unit = append(unit, nal...)
	}
	return unit, key, len(unit) > 0
}

// flush writes the frames still waiting.
func (v *VideoStream) flush() {
	v.mu.Lock()
	ready := make([]*videoFrame, 0, len(v.order))
	for _, ts := range v.order {
		ready = append(ready, v.pending[ts])
	}
	v.pending, v.order = map[uint32]*videoFrame{}, nil
	events := v.writeLocked(ready)
	v.mu.Unlock()
	v.mark(events)
}

func (v *VideoStream) close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.file == nil {
		return v.err
	}
	err := v.err
	if err == nil {
		err = v.out.Flush()
	}
	if closeErr := v.file.Close(); err == nil {
		err = closeErr
	}
	v.file = nil
	if err != nil {
		return fmt.Errorf("finish %s.h264: %w", v.name, err)
	}
	return nil
}

// keyframe reports an H264 RTP payload that carries an IDR slice or a sequence parameter set,
// alone, in a STAP-A, or at the start of a FU-A.
func keyframe(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	const (
		idr, sps   = 5, 7
		stapA, fuA = 24, 28
	)
	switch nal := payload[0] & 0x1F; nal {
	case idr, sps:
		return true
	case stapA:
		for at := 1; at+2 < len(payload); {
			size := int(payload[at])<<8 | int(payload[at+1])
			if t := payload[at+2] & 0x1F; t == idr || t == sps {
				return true
			}
			at += 2 + size
		}
	case fuA:
		return len(payload) > 1 && payload[1]&0x80 != 0 && (payload[1]&0x1F == idr || payload[1]&0x1F == sps)
	}
	return false
}
