package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
)

// A private stdin stream contains one SDP offer and the received RTP datagrams.
// Each record starts with a big-endian uint16 size. No SIP or UDP sockets are opened.
func verifyVideo(in io.Reader, out io.Writer) error {
	reader := bufio.NewReader(in)
	readRecord := func(buf []byte) (int, error) {
		var size uint16
		if err := binary.Read(reader, binary.BigEndian, &size); err != nil {
			return 0, err
		}
		if size == 0 || int(size) > len(buf) {
			return 0, errors.New("invalid field record size")
		}
		return io.ReadFull(reader, buf[:size])
	}
	offer := make([]byte, 8192)
	n, err := readRecord(offer)
	if err != nil {
		return err
	}
	_, format, err := answerSDP(offer[:n], netip.MustParseAddr("127.0.0.1"), 6200, 1)
	if err != nil || format == nil {
		return errors.New("no supported video in the field offer")
	}
	var readErr error
	clip := decodeVideo(format, func(buf []byte) (int, error) {
		n, err := readRecord(buf)
		readErr = err
		return n, err
	})
	if readErr != io.EOF {
		if readErr != nil {
			return fmt.Errorf("incomplete field input: %w", readErr)
		}
		return errors.New("native receiver stopped before the end of the supplied stream")
	}
	if len(clip.mp4) == 0 {
		return errors.New("native receiver could not produce a direct MP4")
	}
	_, err = out.Write(clip.mp4)
	return err
}
