package mediafile

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// audioOutputExts are the files received audio is written to: Ogg/Opus as received, the rest
// converted with ffmpeg.
var audioOutputExts = map[string]bool{".ogg": true, ".opus": true, ".wav": true, ".mp3": true, ".m4a": true, ".flac": true}

// CheckAudioOutput refuses an output path whose extension no audio file has.
func CheckAudioOutput(path string) error {
	if !audioOutputExts[strings.ToLower(filepath.Ext(path))] {
		return fmt.Errorf("audio is written to .ogg, .opus, .wav, .mp3, .m4a or .flac, not %q", filepath.Ext(path))
	}
	return nil
}

// WriteAudio writes received Ogg/Opus to out: copied for .ogg and .opus, converted with ffmpeg
// for the other extensions.
func WriteAudio(ctx context.Context, oggPath, out string) error {
	switch strings.ToLower(filepath.Ext(out)) {
	case ".ogg", ".opus":
		data, err := os.ReadFile(oggPath)
		if err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return fmt.Errorf("writing %s needs ffmpeg, which is not on PATH; write .ogg instead", filepath.Ext(out))
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", SafePathArg(oggPath), SafePathArg(out)}
	if output, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("convert the audio: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}
