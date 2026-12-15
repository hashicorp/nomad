// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package docker

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/hashicorp/nomad/plugins/drivers"
)

const logCursorMaxSize = 2048

type logPosition struct {
	ContainerID string            `json:"container_id"`
	Timestamp   time.Time         `json:"timestamp"`
	Streams     [2]streamPosition `json:"streams"`
}

type streamPosition struct {
	Timestamp time.Time `json:"timestamp"`
	Partial   bool      `json:"partial"`
	Anchor    time.Time `json:"anchor"`
	// Bounded hashes of consecutive chunks at Timestamp. Replay any excess
	// rather than guessing which records survived Docker's own rotation.
	Prefix []byte `json:"prefix"`
}

const chunkHashSize = 16
const maxPrefixBytes = 16 * chunkHashSize

// A cursor belongs to one stream goroutine and is reopened on reconnect.
type logCursor struct {
	root       *os.Root
	path       string
	position   logPosition
	replay     [2]streamPosition
	sinkFailed bool
	dirty      bool
	lastSave   time.Time
}

func openLogCursor(task *drivers.TaskConfig, containerID string, initial time.Time) (*logCursor, error) {
	if !validLogContainerID(containerID) {
		return nil, errors.New("invalid Docker log cursor container ID")
	}
	if task == nil || task.AllocDir == "" || task.Name == "" {
		return nil, errors.New("missing Docker log cursor allocation or task")
	}
	root, err := os.OpenRoot(task.AllocDir)
	if err != nil {
		return nil, err
	}
	c := &logCursor{
		root:     root,
		path:     fmt.Sprintf(".docker-log-cursor-%x", sha256.Sum256([]byte(task.Name))),
		position: logPosition{ContainerID: containerID, Timestamp: initial.UTC()},
	}
	if err := c.load(); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	c.replay = c.position.Streams
	for i := range c.replay {
		if !c.replay[i].Partial {
			c.replay[i].Anchor = time.Time{}
		}
	}
	c.lastSave = time.Now()
	return c, nil
}

func validLogContainerID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for i := range len(id) {
		if b := id[i]; !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

func readLogPosition(root *os.Root, path string) (logPosition, error) {
	var position logPosition
	info, err := root.Lstat(path)
	if err != nil {
		return position, err
	}
	if !info.Mode().IsRegular() {
		return position, errors.New("Docker log cursor is not a regular file")
	}
	// Do not block if the file is replaced with a FIFO between Lstat and OpenFile.
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return position, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return position, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return position, errors.New("Docker log cursor file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, logCursorMaxSize+1))
	if err != nil {
		return position, err
	}
	if len(data) > logCursorMaxSize || json.Unmarshal(data, &position) != nil ||
		!validLogContainerID(position.ContainerID) {
		return position, errors.New("invalid Docker log cursor contents")
	}
	for _, stream := range position.Streams {
		if len(stream.Prefix) > maxPrefixBytes || len(stream.Prefix)%chunkHashSize != 0 ||
			stream.Timestamp.IsZero() != (len(stream.Prefix) == 0) || (position.Timestamp.IsZero() && len(stream.Prefix) != 0) {
			return position, errors.New("invalid Docker log stream position")
		}
	}
	return position, nil
}

func (c *logCursor) load() error {
	position, err := readLogPosition(c.root, c.path)
	if err == nil && position.ContainerID == c.position.ContainerID {
		c.position = position
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return c.save()
}

func (c *logCursor) save() error {
	data, err := json.Marshal(c.position)
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	// A crash can leave this file behind. Only drop the temp name, never
	// follow it, and create its replacement exclusively.
	if err := c.root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := c.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = c.root.Rename(tmp, c.path)
		if err == nil {
			return nil
		}
	}
	if cleanupErr := c.root.Remove(tmp); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
		err = errors.Join(err, cleanupErr)
	}
	return err
}

func (c *logCursor) since() string {
	if c.position.Timestamp.IsZero() {
		return ""
	}
	since := c.position.Timestamp
	// Docker can give all chunks of one partial line the same timestamp,
	// even when newer frames from the other stream appear between them.
	for _, stream := range c.position.Streams {
		if stream.Partial {
			if stream.Timestamp.Before(since) {
				since = stream.Timestamp
			}
			if !stream.Anchor.IsZero() && stream.Anchor.Before(since) {
				since = stream.Anchor
			}
		}
	}
	return since.UTC().Format(time.RFC3339Nano)
}

func (c *logCursor) writeFrame(stream byte, dst io.Writer, frame []byte, flush func() error) error {
	end := bytes.IndexByte(frame[:min(len(frame), len("2006-01-02T15:04:05.000000000+00:00 "))], ' ')
	if end < 0 {
		return errors.New("Docker log frame has no timestamp prefix")
	}
	ts, err := time.Parse(time.RFC3339Nano, string(frame[:end]))
	if err != nil || ts.IsZero() {
		return errors.New("invalid Docker log frame timestamp")
	}
	payload := frame[end+1:]
	hash := sha256.Sum256(payload)
	replay := &c.replay[stream-1]
	pos := &c.position.Streams[stream-1]
	if !replay.Timestamp.IsZero() {
		if ts.Before(replay.Timestamp) {
			if ts.Equal(replay.Anchor) {
				replay.Anchor = time.Time{}
			}
			return nil
		}
		if ts.Equal(replay.Timestamp) && len(replay.Prefix) > 0 {
			// A repeated partial chunk can be byte-identical to an unread
			// one. Require an earlier retained record to prove the prefix
			// was not trimmed before skipping an unfinished line.
			anchored := !replay.Partial || (!pos.Anchor.IsZero() && replay.Anchor.IsZero())
			if anchored && bytes.Equal(replay.Prefix[:chunkHashSize], hash[:chunkHashSize]) {
				replay.Prefix = replay.Prefix[chunkHashSize:]
				return nil
			}
			pos.Prefix = nil
			pos.Anchor = time.Time{}
		}
		*replay = streamPosition{}
	}
	n, err := dst.Write(payload)
	if err != nil || n != len(payload) {
		// The rotator may reset its buffer after a failed periodic flush.
		// A later successful Flush cannot confirm those discarded records.
		c.sinkFailed = true
		if err == nil {
			err = io.ErrShortWrite
		}
		return err
	}
	if !ts.Equal(pos.Timestamp) {
		pos.Anchor = time.Time{}
		if ts.After(pos.Timestamp) && ts.Sub(pos.Timestamp) <= time.Minute {
			pos.Anchor = pos.Timestamp
		}
		pos.Timestamp = ts
		pos.Prefix = pos.Prefix[:0]
	}
	if len(pos.Prefix) < maxPrefixBytes {
		pos.Prefix = append(pos.Prefix, hash[:chunkHashSize]...)
	}
	pos.Partial = len(payload) > 0 && payload[len(payload)-1] != '\n'
	c.position.Timestamp = ts
	c.dirty = true
	if time.Since(c.lastSave) >= time.Second {
		return c.checkpoint(flush)
	}
	return nil
}

func (c *logCursor) checkpoint(flush func() error) error {
	if err := flush(); err != nil {
		c.sinkFailed = true
		return err
	}
	if c.dirty && !c.sinkFailed {
		if err := c.save(); err != nil {
			return err
		}
		c.dirty = false
		c.lastSave = time.Now()
	}
	return nil
}

func (c *logCursor) close(flush func() error) error {
	return errors.Join(c.checkpoint(flush), c.root.Close())
}
