// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package docker

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/plugins/drivers"
)

func TestLogCursorResume(t *testing.T) {
	task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "task"}
	id := strings.Repeat("a", 64)
	flush := func() error { return nil }
	open := func(initial time.Time) *logCursor {
		t.Helper()
		cursor, err := openLogCursor(task, id, initial)
		if err != nil {
			t.Fatal(err)
		}
		return cursor
	}
	closeCursor := func(cursor *logCursor) {
		t.Helper()
		if err := cursor.close(flush); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	write := func(cursor *logCursor, dst io.Writer, frame string) {
		t.Helper()
		stream := byte(1)
		if dst == &stderr {
			stream = 2
		}
		if err := cursor.writeFrame(stream, dst, []byte(frame), flush); err != nil {
			t.Fatal(err)
		}
	}

	cursor := open(time.Time{})
	if s := cursor.since(); s != "" {
		t.Fatalf("new container starts at %q", s)
	}
	closeCursor(cursor)
	cursor = open(time.Now())
	if s := cursor.since(); s != "" {
		t.Fatalf("persisted initial cursor changed to %q", s)
	}
	const first = "2026-09-11T00:00:00.000000001Z"
	const second = "2026-09-11T00:00:00.000000002Z"
	write(cursor, &stdout, first+" first \x00\n")
	write(cursor, &stderr, first+" second\n")
	closeCursor(cursor)
	cursor = open(time.Now())
	if s := cursor.since(); s != first {
		t.Fatalf("resume timestamp = %q, want %q", s, first)
	}
	write(cursor, &stdout, first+" first \x00\n")
	write(cursor, &stderr, first+" second\n")
	write(cursor, &stderr, first+" third\n")
	write(cursor, &stdout, second+" fourth\n")
	// A repeated timestamp in a different run must not consume the old ordinal.
	write(cursor, &stdout, first+" fifth\n")
	closeCursor(cursor)
	if stdout.String() != "first \x00\nfourth\nfifth\n" || stderr.String() != "second\nthird\n" {
		t.Fatalf("unexpected reconstructed streams: stdout=%q stderr=%q", &stdout, &stderr)
	}

	id = strings.Repeat("b", 64)
	initial := time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC)
	cursor = open(initial)
	closeCursor(cursor)
	cursor = open(time.Now())
	if s := cursor.since(); s != initial.Format(time.RFC3339Nano) {
		t.Fatalf("replacement container did not retain activation timestamp: %q", s)
	}
	closeCursor(cursor)
}

func TestLogCursorCheckpointRequiresFlush(t *testing.T) {
	task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "task"}
	id := strings.Repeat("a", 64)
	cursor, err := openLogCursor(task, id, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	const first = "2026-09-11T00:00:00.000000001Z"
	const second = "2026-09-11T00:00:00.000000002Z"
	flushes := 0
	flush := func() error { flushes++; return nil }
	cursor.lastSave = time.Now().Add(-time.Second)
	if err := cursor.writeFrame(1, io.Discard, []byte(first+" one"), flush); err != nil {
		t.Fatal(err)
	}
	cursor.lastSave = time.Now()
	if err := cursor.writeFrame(1, io.Discard, []byte(second+" two"), flush); err != nil {
		t.Fatal(err)
	}
	if flushes != 1 {
		t.Fatalf("flushed %d times within checkpoint interval", flushes)
	}
	wantErr := errors.New("sink failure")
	if err := cursor.close(func() error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("close error = %v, want %v", err, wantErr)
	}
	cursor, err = openLogCursor(task, id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cursor.close(flush); err != nil {
			t.Error(err)
		}
	}()
	if s := cursor.since(); s != first {
		t.Fatalf("resumed unflushed frame: %q", s)
	}
	const secret = "unparseable-secret"
	if err := cursor.writeFrame(1, io.Discard, []byte(secret+" payload"), flush); err == nil ||
		strings.Contains(err.Error(), secret) {
		t.Fatalf("invalid prefix error missing or exposes input: %v", err)
	}
}

func TestLogCursorRejectsUnsafeState(t *testing.T) {
	task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "task"}
	id := strings.Repeat("a", 64)
	if c, err := openLogCursor(task, "../invalid", time.Time{}); err == nil {
		c.root.Close()
		t.Fatal("accepted invalid container ID")
	}
	cursor, err := openLogCursor(task, id, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(task.AllocDir, cursor.path)
	if err := cursor.close(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte(" "), logCursorMaxSize+1), 0600); err != nil {
		t.Fatal(err)
	}
	if c, err := openLogCursor(task, id, time.Time{}); err == nil {
		c.root.Close()
		t.Fatal("accepted oversized state")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if c, err := openLogCursor(task, id, time.Time{}); err == nil {
		c.root.Close()
		t.Fatal("accepted symlink")
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside path was touched: %v", err)
	}
}

func TestLogCursorInterleaved(t *testing.T) {
	task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "task"}
	const anchor = "2026-01-01T09:59:59.123456789Z"
	const a = "2026-01-01T10:00:00.123456789Z"
	const b = "2026-01-01T10:00:01.123456789Z"
	flush := func() error { return nil }
	var out, stderr bytes.Buffer
	for pass := range 3 {
		c, err := openLogCursor(task, strings.Repeat("a", 64), time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if pass == 1 && c.since() != anchor {
			t.Fatalf("resume from %s skips anchor at %s", c.since(), anchor)
		}
		write := func(stream byte, dst io.Writer, frame string) {
			t.Helper()
			if err := c.writeFrame(stream, dst, []byte(frame), flush); err != nil {
				t.Fatal(err)
			}
		}
		if pass < 2 {
			write(1, &out, anchor+" start\n")
		}
		write(1, &out, a+" A")
		write(2, &stderr, b+" B\n")
		if pass > 0 {
			write(1, &out, a+" C\n")
		}
		if err := c.close(flush); err != nil {
			t.Fatal(err)
		}
	}
	if out.String() != "start\nAC\n" || stderr.String() != "B\n" {
		t.Fatalf("replayed stdout=%q stderr=%q", &out, &stderr)
	}
}

func TestLogCursorRotatedPrefix(t *testing.T) {
	for _, next := range []string{"different\n", "identical"} {
		t.Run(strings.TrimSpace(next), func(t *testing.T) {
			task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "writer"}
			id := strings.Repeat("a", 64)
			flush := func() error { return nil }
			const stamp = "2026-01-01T10:00:00.123456789Z "
			c, err := openLogCursor(task, id, time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			for _, frame := range []string{"2026-01-01T09:59:59.123456789Z start\n", stamp + "identical"} {
				if err = c.writeFrame(1, io.Discard, []byte(frame), flush); err != nil {
					t.Fatal(err)
				}
			}
			if err = c.close(flush); err != nil {
				t.Fatal(err)
			}
			c, err = openLogCursor(task, id, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err = c.writeFrame(1, &buf, []byte(stamp+next), flush); err != nil {
				t.Fatal(err)
			}
			if err = c.close(flush); err != nil {
				t.Fatal(err)
			}
			if buf.String() != next {
				t.Fatal("skipped unread chunk after trimmed prefix")
			}
		})
	}
}

func TestLogCursorDiscardedBuffer(t *testing.T) {
	task := &drivers.TaskConfig{AllocDir: t.TempDir(), Name: "task"}
	id := strings.Repeat("a", 64)
	c, err := openLogCursor(task, id, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	flush := func() error { return nil }
	frame := []byte("2026-01-01T10:00:00.123456789Z A\n")
	var buf bytes.Buffer
	if err := c.writeFrame(1, &buf, frame, flush); err != nil {
		t.Fatal(err)
	}
	// A failed periodic flush is reported by the next Write, which resets
	// the rotator's buffer. The final flush then sees an empty buffer.
	buf.Reset()
	r, w := io.Pipe()
	r.Close()
	if err := c.writeFrame(1, w, frame, flush); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	w.Close()
	if err := c.close(flush); err != nil {
		t.Fatal(err)
	}
	c, err = openLogCursor(task, id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer c.close(flush)
	if c.since() != "" {
		t.Fatalf("acknowledged discarded output at %s", c.since())
	}
}
