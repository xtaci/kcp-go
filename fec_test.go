// The MIT License (MIT)
//
// Copyright (c) 2015 xtaci
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package kcp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"math/rand"
	"testing"

	"github.com/klauspost/reedsolomon"
)

func TestShardGroupMarks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start uint32
		size  uint32
	}{
		{name: "cross_word_and_bitmap_boundary", start: 247, size: 13},
		{name: "maximum_group", start: 256, size: 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := newShardGroup()
			for i := tc.size; i > 0; i-- {
				seq := tc.start + i - 1
				if group.Has(seq) {
					t.Fatalf("sequence %d unexpectedly present", seq)
				}
				packet := make(fecPacket, fecHeaderSize)
				binary.LittleEndian.PutUint32(packet, seq)
				group.Push(packet)
			}
			for i := uint32(0); i < tc.size; i++ {
				seq := tc.start + i
				if !group.Has(seq) {
					t.Fatalf("sequence %d missing", seq)
				}
				if got := group.Pop().seqid(); got != seq {
					t.Fatalf("popped sequence %d, want %d", got, seq)
				}
				if group.Has(seq) {
					t.Fatalf("popped sequence %d still present", seq)
				}
			}
		})
	}
}

func TestFECDecodeDuplicateShard(t *testing.T) {
	decoder := newFECDecoder(3, 1)
	packet := make(fecPacket, fecHeaderSize+2)
	binary.LittleEndian.PutUint16(packet[4:], typeData)
	for _, seq := range []uint32{0, 0, 1} {
		binary.LittleEndian.PutUint32(packet, seq)
		decoder.decode(packet)
	}
	group := decoder.shardSet[0]
	if group == nil || group.Len() != 2 {
		t.Fatalf("duplicate shard changed group size: %v", group)
	}

	binary.LittleEndian.PutUint32(packet, 2)
	decoder.decode(packet)
	if group.Len() != 0 {
		t.Fatalf("completed group has %d shards, want 0", group.Len())
	}

	binary.LittleEndian.PutUint32(packet, 0)
	decoder.decode(packet)
	if group.Len() != 1 {
		t.Fatalf("reused group has %d shards, want 1", group.Len())
	}
	for group.Len() > 0 {
		defaultBufferPool.Put(group.Pop())
	}
}

func TestFECDecoderReusesDiscardedShardGroup(t *testing.T) {
	decoder := newFECDecoder(2, 1)
	packet := make(fecPacket, fecHeaderSize+2)
	binary.LittleEndian.PutUint16(packet[4:], typeData)

	decoder.decode(packet)
	oldGroup := decoder.shardSet[0]
	binary.LittleEndian.PutUint32(packet, 12)
	decoder.decode(packet)
	if _, ok := decoder.shardSet[0]; ok {
		t.Fatal("old group was not discarded")
	}

	// Sequence 768 shares its bitmap position with the discarded sequence 0.
	binary.LittleEndian.PutUint32(packet, 768)
	decoder.decode(packet)
	group := decoder.shardSet[256]
	if group != oldGroup || group.Len() != 1 || !group.Has(768) {
		t.Fatal("discarded group was not reset and reused")
	}
	binary.LittleEndian.PutUint32(packet, 769)
	decoder.decode(packet)
	if group.Len() != 0 || group.Has(768) || group.Has(769) {
		t.Fatal("completed group retained packets or marks")
	}
	for _, shard := range decoder.decodeCache {
		if shard != nil {
			t.Fatal("completed group retained a decode buffer")
		}
	}
}

type failingFECCodec struct {
	reedsolomon.Encoder
}

func (f failingFECCodec) ReconstructData(_ [][]byte) error {
	return errors.New("injected reconstruction failure")
}

func TestFECDecoderRecoveryAfterFailure(t *testing.T) {
	encoder := newFECEncoder(2, 1, 0)
	decoder := newFECDecoder(2, 1)
	codec := decoder.codec
	decoder.codec = failingFECCodec{codec}

	for group := range 2 {
		var want []byte
		for i := range 2 {
			packet := make([]byte, fecPacketHeaderSize+32)
			for j := fecPacketHeaderSize; j < len(packet); j++ {
				packet[j] = byte(group + i + j)
			}
			parity := encoder.encode(packet, ^uint32(0))
			if i == 0 {
				want = append([]byte(nil), packet[fecHeaderSize:]...)
				continue
			}
			decoder.decode(packet)
			recovered := decoder.decode(parity[0])
			if group == 0 {
				if len(recovered) != 0 || decoder.shardSet[0].Len() != 0 {
					t.Fatal("failed reconstruction retained data or returned shards")
				}
				for _, shard := range decoder.decodeCache {
					if shard != nil {
						t.Fatal("failed reconstruction retained a decode buffer")
					}
				}
				decoder.codec = codec
				continue
			}
			if len(recovered) != 1 || !bytes.Equal(recovered[0], want) {
				t.Fatal("recovery after failure returned incorrect data")
			}
			for _, shard := range decoder.decodeCache {
				if shard != nil {
					t.Fatal("successful reconstruction retained a decode buffer")
				}
			}
			defaultBufferPool.Puts(recovered)
		}
	}
}

func TestFECEncodeConsecutive(t *testing.T) {
	const (
		dataShards   = 10
		parityShards = 3
		groups       = 10
		payloadSize  = maxPacketSize
	)

	encoder := newFECEncoder(dataShards, parityShards, 0)
	for i := range groups * dataShards {
		data := make([]byte, payloadSize)
		ps := encoder.encode(data, 200)

		if (i+1)%dataShards != 0 {
			if len(ps) != 0 {
				t.Fatalf("data shard %d produced %d parity shards before its group completed", i, len(ps))
			}
			continue
		}
		if len(ps) != parityShards {
			t.Fatalf("completed group %d produced %d parity shards, want %d", i/dataShards, len(ps), parityShards)
		}
		for idx, p := range ps {
			seqid := binary.LittleEndian.Uint32(p)
			expected := uint32((i/dataShards)*(dataShards+parityShards) + dataShards + idx)
			if seqid != expected {
				t.Fatalf("parity shard %d of group %d has sequence %d, want %d", idx, i/dataShards, seqid, expected)
			}
		}
	}
}

func TestFECDecodeLoss(t *testing.T) {
	// This test drops 3 random packets from each group of 10 data shards and
	// 3 parity shards, so each group should be recoverable.
	const dataShards = 10
	const parityShards = 3
	const groupSize = dataShards + parityShards
	const payloadSize = 1400
	decoder := newFECDecoder(dataShards, parityShards)
	t.Logf("dataSize:%v, paritySize:%v", dataShards, parityShards)
	sent := 0
	totalRecovered := 0
	totalParityLost := 0
	rnd := rand.New(rand.NewSource(1))

	for group := range 100 {
		losses := make(map[int]bool)

		lost := 0
		parityLost := 0
		for lost < parityShards {
			pos := rnd.Intn(dataShards + parityShards)
			if !losses[pos] {
				losses[pos] = true
				if pos >= dataShards {
					totalParityLost++
					parityLost++
				}
				lost++
			}
		}

		if len(losses) != parityShards {
			t.Fatalf("Expected %v losses, got %v", parityShards, len(losses))
			return
		}

		recovered := 0
		for i := range dataShards + parityShards {
			sent++
			if losses[i] {
				t.Logf("Lost packet %v in group %v", groupSize*group+i, group)
				continue
			}

			pkt := make([]byte, payloadSize)
			binary.LittleEndian.PutUint32(pkt, uint32(groupSize*group+i))
			if i%(dataShards+parityShards) >= dataShards {
				binary.LittleEndian.PutUint16(pkt[4:], typeParity)
			} else {
				binary.LittleEndian.PutUint16(pkt[4:], typeData)
			}

			rec := decoder.decode(pkt)
			if len(rec) > 0 {
				totalRecovered += len(rec)
				recovered += len(rec)
				t.Log("Recovered", len(rec), "packets from group", group)
			}
		}

		// the recovered packets should equal to the lost data packets
		if recovered != lost-parityLost {
			t.Fatalf("Expected recovered %v packets, got %v", lost-parityLost, recovered)
		}
	}
	t.Log("Total recovered packets:", totalRecovered)
	t.Log("Total parity lost:", totalParityLost)
}

func TestFECDecoderAutoTuneResetsShardState(t *testing.T) {
	const (
		oldDataShards   = 2
		oldParityShards = 1
		newDataShards   = 10
		newParityShards = 3
	)
	encoder := newFECEncoder(newDataShards, newParityShards, 0)
	decoder := newFECDecoder(oldDataShards, oldParityShards)
	if encoder == nil || decoder == nil {
		t.Fatal("failed to create FEC encoder or decoder")
	}

	tuned := false
	tunedAt := uint32(0)
	checkPacket := func(packet []byte) {
		t.Helper()
		seq := binary.LittleEndian.Uint32(packet)
		wasTuned := tuned
		recovered := decoder.decode(fecPacket(packet))
		for _, shard := range recovered {
			defaultBufferPool.Put(shard)
		}

		if !wasTuned && decoder.dataShards == newDataShards && decoder.parityShards == newParityShards {
			tuned = true
			tunedAt = seq
		}
		if tuned && seq == tunedAt+1 {
			shardID := decoder.getShardId(seq)
			if decoder.newestShardId != shardID {
				t.Errorf("newest shard id = %d, want %d after auto-tune", decoder.newestShardId, shardID)
			}
			if _, ok := decoder.shardSet[shardID]; !ok {
				t.Errorf("new shard set %d was discarded after auto-tune", shardID)
			}
		}
	}

	for range 4 {
		for range newDataShards {
			packet := make([]byte, fecPacketHeaderSize+32)
			parity := encoder.encode(packet, ^uint32(0))
			checkPacket(packet)
			for _, shard := range parity {
				checkPacket(shard)
			}
		}
	}

	if !tuned {
		t.Fatal("decoder did not auto-tune to the sender's FEC parameters")
	}
	if tunedAt+1 >= uint32(4*(newDataShards+newParityShards)) {
		t.Fatalf("auto-tune occurred too late: sequence %d", tunedAt)
	}
}

func TestFECDecodeVariablePacketSizes(t *testing.T) {
	const (
		dataShards   = 8
		parityShards = 3
		groups       = 32
		rto          = math.MaxInt32
		minPayload   = 8
		maxPayload   = 900
	)

	encoder := newFECEncoder(dataShards, parityShards, 0)
	decoder := newFECDecoder(dataShards, parityShards)
	if encoder == nil || decoder == nil {
		t.Fatalf("failed to create FEC encoder/decoder")
	}

	rnd := rand.New(rand.NewSource(42))
	missing := make(map[[2]uint32][]byte)

	feed := func(raw []byte) {
		t.Helper()
		packet := append([]byte(nil), raw...)
		recovered := decoder.decode(fecPacket(packet))
		for _, r := range recovered {
			if len(r) < 2 {
				t.Fatalf("recovered shard too small: %d", len(r))
			}
			sz := binary.LittleEndian.Uint16(r)
			if sz < 2 || int(sz) > len(r) {
				t.Fatalf("invalid size %d for buffer len %d", sz, len(r))
			}
			payload := r[2:sz]
			if len(payload) < minPayload {
				t.Fatalf("payload shorter than expected: %d", len(payload))
			}
			groupID := binary.LittleEndian.Uint32(payload)
			shardIdx := binary.LittleEndian.Uint32(payload[4:])
			key := [2]uint32{groupID, shardIdx}
			want, ok := missing[key]
			if !ok {
				t.Fatalf("recovered unexpected or duplicate shard: group %d shard %d", groupID, shardIdx)
			}
			if !bytes.Equal(payload, want) {
				t.Fatalf("recovered group %d shard %d: payload length %d, want %d, or content differs",
					groupID, shardIdx, len(payload), len(want))
			}
			delete(missing, key)
			defaultBufferPool.Put(r)
		}
	}

	for group := range groups {
		losses := map[int]struct{}{
			group % dataShards:       {},
			(group + 3) % dataShards: {},
		}

		for shard := range dataShards {
			payloadLen := minPayload + rnd.Intn(maxPayload-minPayload+1)
			buf := make([]byte, fecPacketHeaderSize+payloadLen)
			payload := buf[fecPacketHeaderSize:]
			binary.LittleEndian.PutUint32(payload, uint32(group))
			binary.LittleEndian.PutUint32(payload[4:], uint32(shard))
			for i := 8; i < len(payload); i++ {
				payload[i] = byte((group + shard + i) & 0xff)
			}

			ps := encoder.encode(buf, uint32(rto))
			t.Log("Encoded group", group, "shard", shard, "payloadLen", payloadLen, "parityShards", len(ps))
			if _, drop := losses[shard]; drop {
				missing[[2]uint32{uint32(group), uint32(shard)}] = bytes.Clone(payload)
			} else {
				feed(buf)
			}

			if len(ps) > 0 {
				for _, p := range ps {
					parity := append([]byte(nil), p...)
					feed(parity)
				}
			}
		}
	}

	for key := range missing {
		t.Errorf("missing recovered shard: group %d shard %d", key[0], key[1])
	}
}

func BenchmarkFECDecode(b *testing.B) {
	const dataSize = 10
	const paritySize = 3
	const payloadSize = maxPacketSize
	decoder := newFECDecoder(dataSize, paritySize)
	b.ReportAllocs()
	b.SetBytes(payloadSize)
	for i := 0; b.Loop(); i++ {
		if rand.Int()%(dataSize+paritySize) == 0 { // random loss
			continue
		}
		pkt := make([]byte, payloadSize)
		binary.LittleEndian.PutUint32(pkt, uint32(i))
		if i%(dataSize+paritySize) >= dataSize {
			binary.LittleEndian.PutUint16(pkt[4:], typeParity)
		} else {
			binary.LittleEndian.PutUint16(pkt[4:], typeData)
		}
		decoder.decode(pkt)
	}
}

func BenchmarkFECDecodeGroup(b *testing.B) {
	const dataShards, parityShards = 10, 3
	const payloadSize = maxPacketSize

	for _, missing := range []int{0, 2} {
		name := "NoLoss"
		if missing != 0 {
			name = "TwoLost"
		}
		b.Run(name, func(b *testing.B) {
			encoder := newFECEncoder(dataShards, parityShards, 0)
			decoder := newFECDecoder(dataShards, parityShards)
			packets := make([]fecPacket, dataShards+parityShards)
			for i := range dataShards {
				packets[i] = make(fecPacket, payloadSize)
				for j := fecPacketHeaderSize; j < payloadSize; j++ {
					packets[i][j] = byte(i + j)
				}
				for j, parity := range encoder.encode(packets[i], ^uint32(0)) {
					packets[dataShards+j] = append(fecPacket(nil), parity...)
				}
			}

			b.ReportAllocs()
			b.SetBytes(dataShards * payloadSize)
			var group uint32
			for b.Loop() {
				recovered := 0
				for i := missing; i < dataShards+missing; i++ {
					pkt := packets[i]
					binary.LittleEndian.PutUint32(pkt, group*uint32(len(packets))+uint32(i))
					shards := decoder.decode(pkt)
					recovered += len(shards)
					defaultBufferPool.Puts(shards)
				}
				if recovered != missing {
					b.Fatalf("recovered %d shards, want %d", recovered, missing)
				}
				group++
			}
		})
	}
}

func BenchmarkFECEncode(b *testing.B) {
	const dataSize = 10
	const paritySize = 3
	const payloadSize = maxPacketSize

	b.ReportAllocs()
	b.SetBytes(payloadSize)
	encoder := newFECEncoder(dataSize, paritySize, 0)
	for b.Loop() {
		data := make([]byte, payloadSize)
		encoder.encode(data, 200)
	}
}

func TestFECPAWS(t *testing.T) {
	const dataShards = 10
	const parityShards = 3
	const shardSize = dataShards + parityShards
	const payloadSize = maxPacketSize

	encoder := newFECEncoder(dataShards, parityShards, 0)
	decoder := newFECDecoder(dataShards, parityShards)

	// Manually set the next sequence number to be near the PAWS boundary
	// We want to test the transition from the last group to the first group
	// paws is a multiple of shardSize.
	// We set next to paws - shardSize, so we are at the start of the last group.
	encoder.next = encoder.paws - uint32(shardSize)

	t.Logf("PAWS: %v, Initial Next: %v", encoder.paws, encoder.next)

	var packets []fecPacket

	// 1. Encode the last group before PAWS
	// This will generate 'dataShards' data packets and 'parityShards' parity packets.
	// Total 'shardSize' packets.
	// Their seqids should be [paws-shardSize, ..., paws-1]
	for i := range dataShards {
		data := make([]byte, payloadSize)
		// We can put some recognizable data
		// Note: fecEncoder writes header at 0-6, and size at 6-8. Payload starts at 8.
		binary.LittleEndian.PutUint32(data[8:], uint32(i))

		ps := encoder.encode(data, 200)

		// Copy data packet
		pkt := make([]byte, len(data))
		copy(pkt, data)
		packets = append(packets, fecPacket(pkt))

		// Copy parity packets
		for _, p := range ps {
			pCopy := make([]byte, len(p))
			copy(pCopy, p)
			packets = append(packets, fecPacket(pCopy))
		}
	}

	// Verify seqids of the first group
	for i, pkt := range packets {
		seqid := pkt.seqid()
		expected := encoder.paws - uint32(shardSize) + uint32(i)
		if seqid != expected {
			t.Fatalf("Group 1: expected seqid %v, got %v", expected, seqid)
		}
	}
	t.Log("Group 1 generated successfully")

	// 2. Encode the first group after PAWS
	// Their seqids should be [0, ..., shardSize-1]
	startIdx := len(packets)
	for i := range dataShards {
		data := make([]byte, payloadSize)
		binary.LittleEndian.PutUint32(data[8:], uint32(i+100)) // Different data

		ps := encoder.encode(data, 200)

		pkt := make([]byte, len(data))
		copy(pkt, data)
		packets = append(packets, fecPacket(pkt))

		for _, p := range ps {
			pCopy := make([]byte, len(p))
			copy(pCopy, p)
			packets = append(packets, fecPacket(pCopy))
		}
	}

	// Verify seqids of the second group
	for i, pkt := range packets[startIdx:] {
		seqid := pkt.seqid()
		expected := uint32(i)
		if seqid != expected {
			t.Fatalf("Group 2: expected seqid %v, got %v", expected, seqid)
		}
	}
	t.Log("Group 2 generated successfully")

	// 3. Feed to decoder with some loss
	// We will lose the last data packet of Group 1 and the first data packet of Group 2
	// to test recovery across the boundary (though recovery is per-group).

	// We drop index 9 (seqid paws-4) and index 13 (seqid 0).
	// Group 1 indices: 0-12. Data: 0-9. Parity: 10-12.
	// Group 2 indices: 13-25. Data: 13-22. Parity: 23-25.

	dropped := make(map[int]bool)
	dropped[9] = true
	dropped[13] = true

	recoveredCount := 0

	for i, pkt := range packets {
		if dropped[i] {
			t.Logf("Dropping packet index %v, seqid %v", i, pkt.seqid())
			continue
		}

		recovered := decoder.decode(pkt)
		if len(recovered) > 0 {
			t.Logf("Recovered %v packets at step %v (seqid %v)", len(recovered), i, pkt.seqid())
			recoveredCount += len(recovered)
			for _, r := range recovered {
				// Verify recovered data
				// r[0:2] is size. r[2:] is payload.
				val := binary.LittleEndian.Uint32(r[2:])
				if val == 9 {
					t.Log("Recovered packet 9 correctly")
				} else if val == 100 {
					t.Log("Recovered packet 13 (val 100) correctly")
				} else {
					t.Errorf("Recovered unexpected data: %v", val)
				}
			}
		}
	}

	if recoveredCount != 2 {
		t.Fatalf("Expected 2 recovered packets, got %v", recoveredCount)
	}

	t.Log("PAWS wrap test passed")
}

func TestFECRTOAndSkipParity(t *testing.T) {
	const dataShards = 3
	const parityShards = 2
	const rto = 50 // 50ms RTO

	enc := newFECEncoder(dataShards, parityShards, 0)

	// Helper to extract seqid from packet
	getSeq := func(b []byte) uint32 {
		return binary.LittleEndian.Uint32(b)
	}

	// --- Scenario 1: Normal case (Time < RTO) ---
	// Send 3 packets quickly
	t.Log("--- Scenario 1: Normal case (Time < RTO) ---")

	// Packet 0
	p0 := make([]byte, 100)
	ps := enc.encode(p0, rto)
	if len(ps) != 0 {
		t.Fatalf("Expected no parity shards yet")
	}
	if seq := getSeq(p0); seq != 0 {
		t.Fatalf("Expected seq 0, got %d", seq)
	}

	// Packet 1
	p1 := make([]byte, 100)
	ps = enc.encode(p1, rto)
	if len(ps) != 0 {
		t.Fatalf("Expected no parity shards yet")
	}
	if seq := getSeq(p1); seq != 1 {
		t.Fatalf("Expected seq 1, got %d", seq)
	}

	// Packet 2 (Trigger parity generation)
	p2 := make([]byte, 100)
	ps = enc.encode(p2, rto)
	if len(ps) != parityShards {
		t.Fatalf("Expected %d parity shards, got %d", parityShards, len(ps))
	}
	if seq := getSeq(p2); seq != 2 {
		t.Fatalf("Expected seq 2, got %d", seq)
	}

	// Check parity seqids
	if seq := getSeq(ps[0]); seq != 3 {
		t.Fatalf("Expected parity[0] seq 3, got %d", seq)
	}
	if seq := getSeq(ps[1]); seq != 4 {
		t.Fatalf("Expected parity[1] seq 4, got %d", seq)
	}

	// --- Scenario 2: Timeout case (Time > RTO) ---
	// Send 2 packets quickly, then simulate time passing before the third.
	t.Log("--- Scenario 2: Timeout case (Time > RTO) ---")

	// Packet 3 (Next data seq should be 5)
	p3 := make([]byte, 100)
	ps = enc.encode(p3, rto)
	if len(ps) != 0 {
		t.Fatalf("Expected no parity shards yet")
	}
	if seq := getSeq(p3); seq != 5 {
		t.Fatalf("Expected seq 5, got %d", seq)
	}

	// Packet 4
	p4 := make([]byte, 100)
	ps = enc.encode(p4, rto)
	if len(ps) != 0 {
		t.Fatalf("Expected no parity shards yet")
	}
	if seq := getSeq(p4); seq != 6 {
		t.Fatalf("Expected seq 6, got %d", seq)
	}

	// Simulate an interval longer than the RTO without waiting in real time.
	enc.tsLatestPacket.Add(-(int64(rto) + 1))

	// Packet 5 (Trigger parity check -> should skip)
	p5 := make([]byte, 100)
	ps = enc.encode(p5, rto)

	// Expect NO parity shards because of timeout
	if len(ps) != 0 {
		t.Fatalf("Expected 0 parity shards due to timeout, got %d", len(ps))
	}
	if seq := getSeq(p5); seq != 7 {
		t.Fatalf("Expected seq 7, got %d", seq)
	}

	// Even though parity was skipped, the sequence ID should have advanced by parityShards (2)
	// So next data packet should be 7 + 1 (current) + 2 (skipped parity) = 10?
	// Wait, let's trace:
	// p5 gets seq 7.
	// encode() calls skipParity() -> enc.next += parityShards.
	// enc.next was 8 (after p5). 8 + 2 = 10.
	// So next packet should have seq 10.

	// --- Verify Sequence ID Growth after Skip ---
	t.Log("--- Verify Sequence ID Growth after Skip ---")

	p6 := make([]byte, 100)
	ps = enc.encode(p6, rto)
	if len(ps) != 0 {
		t.Fatalf("Expected no parity shards at the start of a new group, got %d", len(ps))
	}
	if seq := getSeq(p6); seq != 10 {
		t.Fatalf("Expected seq 10 after skipped parity, got %d", seq)
	}
}

func TestFECDecodeOversizedPacket(t *testing.T) {
	decoder := newFECDecoder(2, 1)
	if decoder == nil {
		t.Fatal("failed to create FEC decoder")
	}

	// Oversized packet (> maxPacketSize) with mismatched flag must be rejected
	// before autoTune sampling or shard allocation.
	oversized := make([]byte, maxPacketSize+1)
	binary.LittleEndian.PutUint32(oversized, 2) // parity slot in 2+1
	binary.LittleEndian.PutUint16(oversized[4:], typeData)

	if recovered := decoder.decode(fecPacket(oversized)); recovered != nil {
		t.Fatalf("expected nil recovery for oversized packet, got %d shards", len(recovered))
	}
	if len(decoder.shardSet) != 0 {
		t.Fatalf("expected oversized packet not to allocate a shard set, got %d", len(decoder.shardSet))
	}
	if decoder.shouldTune {
		t.Fatal("expected oversized packet not to trigger auto-tuning")
	}
}
