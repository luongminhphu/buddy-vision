package spoke

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Event is something a camera of this home saw while the hub could not be reached.
type Event struct {
	Key     string `json:"key"` // given by the outbox
	Camera  string `json:"camera"`
	Kind    string `json:"kind"`
	At      int64  `json:"at"`
	Picture []byte `json:"picture,omitempty"` // JPEG
	Run     *Run   `json:"run,omitempty"`     // not something seen but done; Kind is "run" and Camera may be empty
}

// Outbox keeps events on the disk until the hub has them: one file each, so a power cut loses one at most.
type Outbox struct {
	Dir      string
	Keep     time.Duration // older ones are given up
	MaxBytes int64         // the oldest go first when there are more
}

const (
	maxBatch   = MaxData / 2 // pictures grow by a third on the way
	MaxPicture = maxBatch / 2
)

// Put keeps an event and returns its key. With that key in it, the event takes the place of the one before.
func (o Outbox) Put(e Event) (key string, err error) {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return "", err
	}
	if e.Key == "" {
		e.Key = time.Unix(e.At, 0).UTC().Format("20060102T150405") + "-" + rand.Text()
	}
	raw, err := json.Marshal(e)
	if err == nil {
		err = replaceFile(o.path(e.Key), raw)
	}
	if err != nil {
		return "", err
	}
	return e.Key, o.tidy(time.Now())
}

// replaceFile leaves either the old or the new content, also when the power goes in between.
func replaceFile(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "new-*") // readable only for this account
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil { // the new name, too, would only reach the disk seconds later
		dir.Sync() // Windows can't, and does it by itself
		dir.Close()
	}
	return nil
}

func (o Outbox) path(key string) string { return filepath.Join(o.Dir, key+".json") }

// waiting lists the files, oldest first.
func (o Outbox) waiting() ([]string, error) {
	return filepath.Glob(filepath.Join(o.Dir, "*.json")) // Glob sorts, and the names begin with the time
}

func (o Outbox) tidy(now time.Time) error {
	files, err := o.waiting()
	if err != nil {
		return err
	}
	oldest, total := now.Add(-o.Keep).UTC().Format("20060102T150405"), int64(0)
	for _, path := range slices.Backward(files) {
		if info, err := os.Stat(path); err == nil {
			total += info.Size()
		}
		if total > o.MaxBytes || filepath.Base(path) < oldest {
			os.Remove(path)
		}
	}
	return nil
}

// Send empties the outbox into the hub. A file goes only after the hub said that it has the event.
func (o Outbox) Send(ctx context.Context, tell func(ctx context.Context, do string, data any) (json.RawMessage, error)) error {
	for {
		files, err := o.waiting()
		if err != nil || len(files) == 0 {
			return err
		}
		batch, size := []Event{}, 0
		for _, path := range files {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if len(batch) > 0 && size+len(raw) > maxBatch {
				break
			}
			var e Event
			if json.Unmarshal(raw, &e) != nil || e.Key+".json" != filepath.Base(path) || len(raw) > maxBatch {
				slog.Warn("an event kept here can't be sent", "file", filepath.Base(path))
				os.Remove(path)
				continue
			}
			batch, size = append(batch, e), size+len(raw)
		}
		if len(batch) == 0 {
			continue
		}
		answer, err := tell(ctx, "events", batch)
		if err != nil {
			return err
		}
		var saved []string
		if err := json.Unmarshal(answer, &saved); err != nil {
			return err
		}
		gone := 0
		for _, e := range batch {
			if slices.Contains(saved, e.Key) {
				if err := os.Remove(o.path(e.Key)); err != nil {
					return err
				}
				gone++
			}
		}
		if gone == 0 {
			return errors.New("the hub saved none of the events")
		}
	}
}
