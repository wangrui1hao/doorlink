package main

import (
	"bytes"
	"fmt"
	"log"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"
)

type recording struct {
	raw, mp4        []byte
	frames          int
	callID, station string
}

type picture struct {
	stamp uint32
	nals  [][]byte
}

type movie struct {
	pictures []picture
	sps, pps []byte
	unusable bool
}

func (m *movie) add(stamp uint32, au [][]byte, sps, pps []byte) {
	if m.unusable {
		return
	}
	pic := picture{stamp: stamp}
	hasPicture := false
	for _, n := range au {
		if len(n) == 0 {
			continue
		}
		kind := n[0] & 31
		hasPicture = hasPicture || kind == 1 || kind == 5
		if kind != 7 && kind != 8 && kind != 9 {
			pic.nals = append(pic.nals, n)
		}
	}
	if !hasPicture {
		return
	}
	if len(m.pictures) == 0 {
		m.sps = bytes.Clone(sps)
		m.pps = bytes.Clone(pps)
	} else if !bytes.Equal(m.sps, sps) || !bytes.Equal(m.pps, pps) {
		m.unusable = true
		return
	}
	last := len(m.pictures) - 1
	if last >= 0 && m.pictures[last].stamp == stamp {
		// Two complete pictures cannot share a decode instant here.
		m.unusable = true
		return
	}
	m.pictures = append(m.pictures, pic)
}

// MP4 stores durations in decoding order and presentation offsets for B pictures.
// All timestamp differences below use the negotiated 90 kHz RTP clock, including rollover.
func (m *movie) finish() ([]byte, error) {
	if m.unusable || len(m.pictures) == 0 {
		return nil, nil
	}
	track := &pmp4.Track{ID: 1, TimeScale: 90000, Codec: &codecs.H264{SPS: m.sps, PPS: m.pps}}
	var extractor h264.DTSExtractor
	extractor.Initialize()
	var lastDTS int64
	for i, p := range m.pictures {
		pts := int64(int32(p.stamp - m.pictures[0].stamp))
		au := p.nals
		if i == 0 {
			au = append([][]byte{m.sps, m.pps}, au...)
		}
		dts, err := extractor.Extract(au, pts)
		if err != nil {
			return nil, err
		}
		offset := pts - dts
		if offset < 0 || offset > 90000*4 {
			return nil, fmt.Errorf("invalid H.264 composition offset")
		}
		if i > 0 {
			delta := dts - lastDTS
			if delta <= 0 || delta > 90000*4 {
				return nil, fmt.Errorf("invalid RTP picture spacing")
			}
			track.Samples[i-1].Duration = uint32(delta)
		} else {
			track.TimeOffset = int32(dts)
		}
		lastDTS = dts
		payload, err := h264.AVCC(p.nals).Marshal()
		if err != nil {
			return nil, err
		}
		track.Samples = append(track.Samples, &pmp4.Sample{PTSOffset: int32(offset), IsNonSyncSample: !h264.IsRandomAccess(p.nals),
			PayloadSize: uint32(len(payload)), GetPayload: func() ([]byte, error) { return payload, nil }})
	}
	last := len(track.Samples) - 1
	if last > 0 {
		track.Samples[last].Duration = track.Samples[last-1].Duration
	} else {
		track.Samples[last].Duration = 3600
	}
	var out bytes.Buffer
	presentation := pmp4.Presentation{Tracks: []*pmp4.Track{track}}
	if err := presentation.Marshal(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (m *movie) recording(raw []byte) recording {
	mp4, err := m.finish()
	if err != nil {
		log.Printf("MP4 mux skipped: %v", err)
	}
	return recording{raw: raw, mp4: mp4, frames: len(m.pictures)}
}
