// Command interest-vectors writes and checks the BRC-223 conformance corpora
// with the reference implementation, shard-common's interest package: wire
// version 0 in ../vectors/multicast-interest-v1.json, and wire version 1 in
// ../vectors/multicast-interest-v2.json (see v2.go).
//
//	go run . gen ../vectors/multicast-interest-v1.json
//	go run . check ../vectors/multicast-interest-v1.json
//	go run . gen2 ../vectors/multicast-interest-v2.json
//	go run . check2 ../vectors/multicast-interest-v2.json
//
// gen builds every datagram with the reference encoders. check decodes every
// datagram with the reference decoders, compares each field with the corpus,
// encodes the decoded message again and requires the same bytes, and requires
// every invalid datagram to be refused. The independent oracle,
// ../vectors/verify-interest.mjs, shares no code with either.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"

	"github.com/lightwebinc/shard-common/interest"
)

type vector struct {
	ID       string         `json:"id"`
	Clause   string         `json:"clause"`
	Kind     string         `json:"kind"`
	Fields   map[string]any `json:"fields"`
	Hex      string         `json:"hex"`
	FromText bool           `json:"printedInTheText,omitempty"`
	Held     *[]string      `json:"heldTopics,omitempty"`
}

type invalid struct {
	ID     string `json:"id"`
	Clause string `json:"clause"`
	Kind   string `json:"kind"`
	Hex    string `json:"hex"`
	Why    string `json:"why"`
}

type corpus struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Version   string            `json:"version"`
	Note      string            `json:"note"`
	Reference string            `json:"reference_impl"`
	Standard  map[string]string `json:"standardSource"`
	License   string            `json:"license"`
	By        string            `json:"contributor"`
	Topics    map[string]string `json:"topics"`
	Vectors   []vector          `json:"vectors"`
	Invalid   []invalid         `json:"invalid"`
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "interest-vectors: "+format+"\n", args...)
	os.Exit(1)
}

func must[T any](v T, err error) T {
	if err != nil {
		die("%v", err)
	}
	return v
}

func topic(name string) interest.TopicID { return interest.TopicID(sha256.Sum256([]byte(name))) }

func x64(v uint64) string { return fmt.Sprintf("%016x", v) }

func headerFields(h interest.Header) map[string]any {
	return map[string]any{
		"flags": int(h.Flags), "version": int(h.Version), "hops": int(h.Hops), "result": int(h.Result),
		"count": int(h.Count), "senderId": x64(h.SenderID), "token": x64(h.Token), "seq": x64(h.Seq),
	}
}

// tlvs lists an extension area, or gives nil (JSON null) for an area that does
// not parse: the datagram is still well formed, and a receiver refuses the
// records the area applies to.
func tlvs(area []byte) []any {
	parsed, err := interest.ParseTLVs(area)
	if err != nil {
		return nil
	}
	out := []any{}
	for _, t := range parsed {
		out = append(out, map[string]any{"type": int(t.Type), "valueHex": hex.EncodeToString(t.Value)})
	}
	return out
}

// describe decodes one datagram with the reference decoders and returns the
// fields the corpus records, and the bytes the reference encoders give back.
func describe(kind string, b []byte) (map[string]any, []byte, error) {
	switch kind {
	case "announce":
		m, err := interest.DecodeAnnounce(b)
		if err != nil {
			return nil, nil, err
		}
		f := headerFields(m.Header)
		records := []any{}
		for _, r := range m.Records {
			records = append(records, map[string]any{
				"topicId": hex.EncodeToString(r.Topic[:]), "lifetime": int64(r.Lifetime), "extensions": tlvs(r.Ext),
			})
		}
		f["records"], f["extensions"] = records, tlvs(m.Ext)
		again, err := m.Append(nil)
		return f, again, err
	case "digest":
		m, err := interest.DecodeDigest(b)
		if err != nil {
			return nil, nil, err
		}
		f := headerFields(m.Header)
		f["since"], f["setCount"], f["setDigest"] = x64(m.Since), int64(m.SetCount), hex.EncodeToString(m.SetDigest[:])
		again, err := m.Append(nil)
		return f, again, err
	case "ack":
		m, err := interest.DecodeAck(b)
		if err != nil {
			return nil, nil, err
		}
		f := headerFields(m.Header)
		f["body"] = m.Result.HasBody()
		if m.Result.HasBody() {
			statuses := []any{}
			for _, s := range m.Statuses {
				statuses = append(statuses, map[string]any{"index": int(s.Index), "status": int(s.Status)})
			}
			f["lastSeq"], f["setCount"], f["scopeGen"] = x64(m.LastSeq), int64(m.SetCount), fmt.Sprintf("%08x", m.ScopeGen)
			f["setDigest"] = hex.EncodeToString(m.SetDigest[:])
			f["lifetimeMin"], f["lifetimeDefault"], f["lifetimeMax"] = int64(m.LifetimeMin), int64(m.LifetimeDefault), int64(m.LifetimeMax)
			f["statuses"], f["extensions"] = statuses, tlvs(m.Ext)
		}
		again, err := m.Append(nil)
		return f, again, err
	case "resync":
		h, err := interest.DecodeHeader(b)
		if err != nil {
			return nil, nil, err
		}
		if h.Type != interest.MsgResync || len(b) != interest.HeaderSize {
			return nil, nil, interest.ErrMalformed
		}
		if h.Flags != 0 || h.Version != 0 || h.Token != 0 || h.Seq != 0 {
			return headerFields(h), b, nil // the header test vector sets fields a real RESYNC leaves zero
		}
		again, err := (&interest.Resync{Header: h}).Append(nil)
		return headerFields(h), again, err
	case "scope":
		s, err := interest.ParseScope(b)
		if err != nil {
			return nil, nil, err
		}
		gen := s.Generation()
		// The form a receiver sends: built again from the decoded scope.
		rebuilt, err := interest.NewScope(s.Domain(), s.ShardBits(), gen, s.Groups())
		if s.All() {
			rebuilt, err = interest.AllScope(s.Domain(), s.ShardBits(), gen)
		}
		if err != nil {
			return nil, nil, err
		}
		// ScopeGen is the checksum of the value a receiver sends. A sender takes
		// it from the ACK and never computes it, so a scope in the other form
		// has none to record.
		receiverForm, scopeGen := bytes.Equal(rebuilt.Value(), b), ""
		if receiverForm {
			scopeGen = fmt.Sprintf("%08x", s.Gen())
		}
		groups := []any{}
		for _, g := range s.Groups() {
			groups = append(groups, fmt.Sprintf("%04x", g))
		}
		example := topic("tm_example")
		return map[string]any{
			"domain": int(s.Domain()), "shardBits": int(s.ShardBits()), "all": s.All(), "generationId": hex.EncodeToString(gen[:]),
			"groups": groups, "scopeGen": scopeGen,
			"groupOfTmExample": fmt.Sprintf("%04x", s.GroupOf(example)), "containsTmExample": s.Contains(example),
			"receiverForm": receiverForm,
		}, b, nil
	case "delivery":
		d, err := interest.ParseDelivery(b)
		if err != nil {
			return nil, nil, err
		}
		again, err := d.AppendValue(nil)
		source := ""
		if d.Source.IsValid() {
			source = d.Source.String()
		}
		return map[string]any{"kind": int(d.Kind), "encoding": int(d.Encoding), "address": d.Addr.String(), "port": int(d.Port), "source": source}, again, err
	}
	return nil, nil, fmt.Errorf("unknown kind %q", kind)
}

func build() corpus {
	example, second, third := topic("tm_example"), topic("tm_second"), topic("tm_third")
	delivery := must((&interest.Delivery{Kind: 1, Encoding: interest.EncodeRecords, Addr: netip.MustParseAddr("2001:db8::10"), Port: 9171}).AppendValue(nil))
	delivery4 := must((&interest.Delivery{Kind: 1, Encoding: interest.EncodeRecords, Addr: netip.MustParseAddr("192.0.2.10"), Port: 9171}).AppendValue(nil))
	var one, three interest.SetDigest
	one.Toggle(example)
	for _, t := range []interest.TopicID{example, second, third} {
		three.Toggle(t)
	}
	scope := must(interest.NewScope(1, 8, [16]byte{1}, []uint16{0x1001, 0x10FE}))
	sender := uint64(0x0123456789ABCDEF)
	token := uint64(0xFFC6762020336B01)
	type item struct {
		id, clause, kind string
		text             bool
		bytes            []byte
	}
	enc := func(m interface{ Append([]byte) ([]byte, error) }) []byte { return must(m.Append(nil)) }
	items := []item{
		{"brc223.header.every-field", "Header; Test Vectors 1", "resync", true,
			must(hex.DecodeString("e3e1f3e802bf53a507030000000000001122334455667788" + "99aabbccddeeff00" + "0102030405060708"))},
		{"brc223.announce.one-record-with-delivery", "ANNOUNCE; Extensions; Test Vectors 2", "announce", true,
			enc(&interest.Announce{Header: interest.Header{Type: interest.MsgAnnounce, Flags: interest.FlagScopeWanted | interest.FlagSync, SenderID: sender, Token: token, Seq: 0x1001},
				Records: []interest.Record{{Topic: example, Lifetime: interest.LifetimeDefault, Ext: interest.AppendTLV(nil, interest.ExtDelivery, delivery)}}})},
		{"brc223.ack.address-not-honored", "ACK; Statuses; Test Vectors 2", "ack", true,
			enc(&interest.Ack{Header: interest.Header{Type: interest.MsgAck, SenderID: sender, Token: token, Seq: 0x1001},
				LastSeq: 0x1001, SetCount: 1, SetDigest: one, LifetimeMin: 30, LifetimeDefault: 300, LifetimeMax: 3600,
				Statuses: []interest.RecordStatus{{Index: 0, Status: interest.StatusAddressNotHonored}}})},
		{"brc223.scope.list", "Delivered Scope; Test Vectors 3", "scope", true, scope.Value()},
		{"brc223.delivery.unicast-records-ipv6", "Delivery Addresses", "delivery", false, delivery},
		{"brc223.announce.empty", "ANNOUNCE", "announce", false,
			enc(&interest.Announce{Header: interest.Header{Type: interest.MsgAnnounce, SenderID: sender, Token: token, Seq: 0x1002}})},
		{"brc223.announce.withdraw-set-and-extension", "ANNOUNCE; Extensions", "announce", false,
			enc(&interest.Announce{Header: interest.Header{Type: interest.MsgAnnounce, Hops: 2, SenderID: sender, Token: token, Seq: 0x1003},
				Records: []interest.Record{{Topic: second, Lifetime: interest.LifetimeWithdraw}, {Topic: third, Lifetime: 300}},
				Ext:     interest.AppendTLV(nil, 0x7E, []byte{0xCA, 0xFE})})},
		{"brc223.digest.first-contact", "DIGEST", "digest", false,
			enc(&interest.Digest{Header: interest.Header{Type: interest.MsgDigest, SenderID: sender, Seq: 0x1000}})},
		{"brc223.digest.refresh-three-topics", "DIGEST", "digest", false,
			enc(&interest.Digest{Header: interest.Header{Type: interest.MsgDigest, SenderID: sender, Token: token, Seq: 0x1004}, SetCount: 3, SetDigest: three})},
		{"brc223.digest.end-of-replay", "DIGEST", "digest", false,
			enc(&interest.Digest{Header: interest.Header{Type: interest.MsgDigest, SenderID: sender, Token: token, Seq: 0x1006}, Since: 0x1005, SetCount: 1, SetDigest: one})},
		{"brc223.digest.probe", "DIGEST; Header flags", "digest", false,
			enc(&interest.Digest{Header: interest.Header{Type: interest.MsgDigest, Flags: interest.FlagProbe | interest.FlagScopeWanted, SenderID: sender, Token: token, Seq: 0x1007}})},
		{"brc223.ack.token", "ACK", "ack", false,
			enc(&interest.Ack{Header: interest.Header{Type: interest.MsgAck, Result: interest.ResultToken, SenderID: sender, Token: token, Seq: 0x1000}})},
		{"brc223.ack.version", "ACK; Header, Version", "ack", false,
			enc(&interest.Ack{Header: interest.Header{Type: interest.MsgAck, Result: interest.ResultVersion, SenderID: sender, Seq: 0x1000}})},
		{"brc223.ack.mismatch", "ACK", "ack", false,
			enc(&interest.Ack{Header: interest.Header{Type: interest.MsgAck, Result: interest.ResultMismatch, SenderID: sender, Token: token, Seq: 0x1004},
				LastSeq: 0x1003, SetCount: 1, SetDigest: one, LifetimeMin: 30, LifetimeDefault: 300, LifetimeMax: 3600})},
		{"brc223.ack.scope-and-two-statuses", "ACK; Statuses; Delivered Scope", "ack", false,
			enc(&interest.Ack{Header: interest.Header{Type: interest.MsgAck, SenderID: sender, Token: token, Seq: 0x1008},
				LastSeq: 0x1008, SetCount: 1, ScopeGen: scope.Gen(), SetDigest: one, LifetimeMin: 30, LifetimeDefault: 300, LifetimeMax: 3600,
				Statuses: []interest.RecordStatus{{Index: 0, Status: interest.StatusNotServed}, {Index: 2, Status: interest.StatusOverCap}},
				Ext:      interest.AppendTLV(nil, interest.ExtScope, scope.Value())})},
		{"brc223.resync.every-sender", "RESYNC", "resync", false,
			enc(&interest.Resync{Header: interest.Header{Type: interest.MsgResync}})},
		{"brc223.announce.message-area-delivery", "ANNOUNCE; Extensions; Delivery Addresses", "announce", false,
			enc(&interest.Announce{Header: interest.Header{Type: interest.MsgAnnounce, SenderID: sender, Token: token, Seq: 0x1009},
				Records: []interest.Record{{Topic: example, Lifetime: 300}, {Topic: second, Lifetime: 300, Ext: interest.AppendTLV(nil, interest.ExtDelivery, delivery4)}},
				Ext:     interest.AppendTLV(nil, interest.ExtDelivery, delivery)})},
		{"brc223.announce.record-area-does-not-parse", "Extensions, the critical bit", "announce", false,
			enc(&interest.Announce{Header: interest.Header{Type: interest.MsgAnnounce, SenderID: sender, Token: token, Seq: 0x100A},
				Records: []interest.Record{{Topic: example, Lifetime: 300, Ext: []byte{0x01, 0x00, 0x16, 0x01}}, {Topic: second, Lifetime: 300}}})},
		{"brc223.scope.bitmap", "Delivered Scope", "scope", false,
			must(interest.NewScope(1, 4, [16]byte{2}, []uint16{0x1000, 0x1003, 0x100F})).Value()},
		{"brc223.scope.all", "Delivered Scope", "scope", false, must(interest.AllScope(1, 8, [16]byte{1})).Value()},
		{"brc223.scope.zero-bits", "Delivered Scope", "scope", false, must(interest.NewScope(1, 0, [16]byte{3}, []uint16{0x1000})).Value()},
		{"brc223.scope.empty-list", "Delivered Scope", "scope", false, must(interest.NewScope(1, 8, [16]byte{1}, nil)).Value()},
		{"brc223.scope.list-where-a-bitmap-is-shorter", "Delivered Scope", "scope", false,
			scopeBytes(1, 4, 0, 3, 0x10, 0x00, 0x10, 0x03, 0x10, 0x0F)},
		{"brc223.delivery.unicast-records-ipv4", "Delivery Addresses", "delivery", false, delivery4},
		{"brc223.delivery.multicast-frames-ipv6", "Delivery Addresses", "delivery", false,
			must((&interest.Delivery{Kind: 2, Encoding: interest.EncodeFrames, Addr: netip.MustParseAddr("ff05::b"), Port: 9001}).AppendValue(nil))},
		{"brc223.delivery.source-specific-ipv4", "Delivery Addresses", "delivery", false,
			must((&interest.Delivery{Kind: 3, Encoding: interest.EncodeFrames, Addr: netip.MustParseAddr("232.1.1.1"), Port: 9001, Source: netip.MustParseAddr("192.0.2.1")}).AppendValue(nil))},
	}
	c := corpus{
		ID: "transport.multicast-interest-v1", Version: "1.0.1", License: "Apache-2.0", By: "Lightweb Inc.",
		Name:      "Multicast topic interest: the header, ANNOUNCE, DIGEST, ACK and RESYNC, extensions, the delivered scope and delivery addresses",
		Note:      "Bytes come from the reference encoders. Every field they encode is recorded, so an implementation of the BRC text can rebuild each datagram. Vectors marked printedInTheText are the BRC's own test vectors, asserted byte for byte.",
		Reference: "github.com/lightwebinc/shard-common@" + modVersion("github.com/lightwebinc/shard-common"),
		Standard: map[string]string{
			"repository": "https://github.com/bsv-blockchain/BRCs", "pullRequest": "391",
			"commit": "8c1a7f4d", "path": "transactions/0223.md", "status": "merged as BRC-223, wire version 0",
		},
		Invalid: []invalid{},
		Topics:  map[string]string{},
	}
	for _, name := range []string{"tm_example", "tm_second", "tm_third"} {
		id := topic(name)
		c.Topics[name] = hex.EncodeToString(id[:])
	}
	// The set a receiver holds for the sender when it sends, or a sender holds
	// when it sends: what SetCount and SetDigest are computed over.
	held := map[string][]string{
		"brc223.ack.address-not-honored":     {"tm_example"},
		"brc223.digest.first-contact":        {},
		"brc223.digest.probe":                {},
		"brc223.digest.refresh-three-topics": {"tm_example", "tm_second", "tm_third"},
		"brc223.digest.end-of-replay":        {"tm_example"},
		"brc223.ack.mismatch":                {"tm_example"},
		"brc223.ack.scope-and-two-statuses":  {"tm_example"},
	}
	for _, it := range items {
		fields, _, err := describe(it.kind, it.bytes)
		if err != nil {
			die("%s: %v", it.id, err)
		}
		c.Vectors = append(c.Vectors, vector{ID: it.id, Clause: it.clause, Kind: it.kind, Fields: fields, Hex: hex.EncodeToString(it.bytes), FromText: it.text, Held: heldOf(held, it.id)})
	}
	digest := items[8].bytes
	resync := items[15].bytes
	bare := enc(&interest.Announce{Header: interest.Header{Type: interest.MsgAnnounce, SenderID: sender, Token: token, Seq: 0x1001},
		Records: []interest.Record{{Topic: example, Lifetime: 300}}})
	withExt := items[1].bytes
	noStatus := enc(&interest.Ack{Header: interest.Header{Type: interest.MsgAck, SenderID: sender, Token: token, Seq: 0x1001},
		LastSeq: 0x1001, SetCount: 1, SetDigest: one, LifetimeMin: 30, LifetimeDefault: 300, LifetimeMax: 3600})
	mutate := func(b []byte, at int, v byte) []byte { c := bytes.Clone(b); c[at] = v; return c }
	count := func(b []byte, n byte) []byte { return mutate(b, 13, n) }
	v6 := netip.MustParseAddr("2001:db8::10").AsSlice()
	group6 := netip.MustParseAddr("ff05::b").AsSlice()
	del := func(kind, family byte, addrs ...[]byte) []byte {
		out := []byte{kind, 1, family, 0, 0x23, 0xD3}
		for _, a := range addrs {
			out = append(out, a...)
		}
		return out
	}
	for _, bad := range []struct {
		id, clause, kind, why string
		bytes                 []byte
	}{
		{"brc223.reject.short", "Header", "resync", "39 bytes: shorter than the header", resync[:39]},
		{"brc223.reject.long", "Transport", "announce", "1,233 bytes: longer than a message may be", append(bytes.Clone(items[5].bytes), make([]byte, 1233-40)...)},
		{"brc223.reject.magic", "Header", "resync", "the first byte of the magic is changed", mutate(resync, 0, 0xE4)},
		{"brc223.reject.protocol-version", "Header", "resync", "ProtoVer is not 0x02BF", mutate(resync, 5, 0xBE)},
		{"brc223.reject.message-type", "Header", "resync", "MsgType 0x54 is not an interest message", mutate(resync, 6, 0x54)},
		{"brc223.reject.digest-short", "DIGEST", "digest", "87 bytes: a DIGEST shorter than 88 bytes", digest[:87]},
		{"brc223.reject.announce-count", "ANNOUNCE", "announce", "Count 2 with one whole record and nothing after it", count(bare, 2)},
		{"brc223.reject.announce-extension-length", "ANNOUNCE", "announce", "the record's ExtLen runs one byte past the end of the datagram", withExt[:len(withExt)-1]},
		{"brc223.reject.ack-body-short", "ACK", "ack", "result 0, Count 0 and 99 bytes: the body is not whole", noStatus[:99]},
		{"brc223.reject.ack-statuses", "ACK", "ack", "Count 1 with a whole body and no status", count(noStatus, 1)},
		{"brc223.reject.scope.short", "Delivered Scope", "scope", "21 bytes: shorter than the fixed part", scopeBytes(1, 8, 0, 0)[:21]},
		{"brc223.reject.scope.domain", "Delivered Scope", "scope", "domain 0x0F", scopeBytes(0x0F, 4, 1, 0)},
		{"brc223.reject.scope.shard-bits", "Delivered Scope", "scope", "ShardBits 16", scopeBytes(1, 16, 1, 0)},
		{"brc223.reject.scope.shard-bits-domain-0", "Delivered Scope", "scope", "ShardBits 13 on domain 0x0", scopeBytes(0, 13, 1, 0)},
		{"brc223.reject.scope.past-the-planes", "Delivered Scope", "scope", "domain 0x0E at 13 bits ends past 0xF800", scopeBytes(0x0E, 13, 1, 0)},
		{"brc223.reject.scope.all-with-groups", "Delivered Scope", "scope", "All with N 1 and a group", scopeBytes(1, 8, 1, 1, 0x10, 0x01)},
		{"brc223.reject.scope.list-length", "Delivered Scope", "scope", "N 2 with one group", scopeBytes(1, 8, 0, 2, 0x10, 0x01)},
		{"brc223.reject.scope.list-descending", "Delivered Scope", "scope", "groups 0x10FE, 0x1001", scopeBytes(1, 8, 0, 2, 0x10, 0xFE, 0x10, 0x01)},
		{"brc223.reject.scope.list-duplicate", "Delivered Scope", "scope", "group 0x1001 twice", scopeBytes(1, 8, 0, 2, 0x10, 0x01, 0x10, 0x01)},
		{"brc223.reject.scope.list-outside-the-plane", "Delivered Scope", "scope", "group 0x1100 at 8 bits on domain 0x1", scopeBytes(1, 8, 0, 1, 0x11, 0x00)},
		{"brc223.reject.scope.bitmap-length", "Delivered Scope", "scope", "a 1-byte bitmap at 4 bits, which needs 2", scopeBytes(1, 4, 2, 1, 0x01)},
		{"brc223.reject.scope.bitmap-past-the-width", "Delivered Scope", "scope", "bit 5 set at 2 bits", scopeBytes(1, 2, 2, 1, 0x20)},
		{"brc223.reject.delivery.short", "Delivery Addresses", "delivery", "an IPv6 address of 15 bytes", del(1, 6, v6[:15])},
		{"brc223.reject.delivery.trailing", "Delivery Addresses", "delivery", "one byte after the address", del(1, 6, v6, []byte{0})},
		{"brc223.reject.delivery.kind", "Delivery Addresses", "delivery", "kind 4", del(4, 6, v6)},
		{"brc223.reject.delivery.family", "Delivery Addresses", "delivery", "family 5", del(1, 5, v6)},
		{"brc223.reject.delivery.unicast-to-a-group", "Delivery Addresses", "delivery", "kind 1 with a multicast address", del(1, 6, group6)},
		{"brc223.reject.delivery.unicast-unspecified", "Delivery Addresses", "delivery", "kind 1 with the unspecified address", del(1, 6, make([]byte, 16))},
		{"brc223.reject.delivery.multicast-to-a-host", "Delivery Addresses", "delivery", "kind 2 with a unicast address", del(2, 6, v6)},
		{"brc223.reject.delivery.source-missing", "Delivery Addresses", "delivery", "kind 3 with no Source", del(3, 6, group6)},
		{"brc223.reject.delivery.source-is-a-group", "Delivery Addresses", "delivery", "kind 3 with a multicast Source", del(3, 6, group6, group6)},
	} {
		if _, _, err := describe(bad.kind, bad.bytes); err == nil {
			die("%s: the reference decoder accepts it", bad.id)
		}
		c.Invalid = append(c.Invalid, invalid{ID: bad.id, Clause: bad.clause, Kind: bad.kind, Hex: hex.EncodeToString(bad.bytes), Why: bad.why})
	}
	return c
}

func heldOf(held map[string][]string, id string) *[]string {
	if set, ok := held[id]; ok {
		return &set
	}
	return nil
}

// scopeBytes writes a scope value by hand, for forms the encoder never gives.
func scopeBytes(domain, bits, flags byte, n uint16, rest ...byte) []byte {
	out := []byte{domain, bits, flags, 0, 9, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, byte(n >> 8), byte(n)}
	return append(out, rest...)
}

func main() {
	if len(os.Args) != 3 {
		die("usage: interest-vectors gen|check|gen2|check2 FILE")
	}
	switch os.Args[1] {
	case "gen":
		out := must(json.MarshalIndent(build(), "", "  "))
		if err := os.WriteFile(os.Args[2], append(out, '\n'), 0o644); err != nil {
			die("%v", err)
		}
	case "check":
		var c corpus
		if err := json.Unmarshal(must(os.ReadFile(os.Args[2])), &c); err != nil {
			die("%v", err)
		}
		for _, v := range c.Vectors {
			b := must(hex.DecodeString(v.Hex))
			fields, again, err := describe(v.Kind, b)
			if err != nil {
				die("%s: %v", v.ID, err)
			}
			want, got := must(json.Marshal(v.Fields)), must(json.Marshal(fields))
			if !bytes.Equal(want, got) {
				die("%s: fields differ:\n corpus    %s\n reference %s", v.ID, want, got)
			}
			if !bytes.Equal(again, b) {
				die("%s: the reference encoder gives other bytes", v.ID)
			}
			if v.Held != nil {
				var d interest.SetDigest
				for _, name := range *v.Held {
					d.Toggle(topic(name))
				}
				if fields["setDigest"] != hex.EncodeToString(d[:]) || fields["setCount"] != int64(len(*v.Held)) {
					die("%s: SetCount and SetDigest are not those of the held topics", v.ID)
				}
			}
			fmt.Printf("reference %s decodes to the corpus fields and encodes to the same bytes\n", v.ID)
		}
		for _, v := range c.Invalid {
			if _, _, err := describe(v.Kind, must(hex.DecodeString(v.Hex))); err == nil {
				die("%s: accepted", v.ID)
			}
			fmt.Printf("reference %s rejected\n", v.ID)
		}
		fmt.Printf("reference: %d vectors and %d rejects agree with shard-common\n", len(c.Vectors), len(c.Invalid))
	case "gen2":
		out := must(json.MarshalIndent(build2(), "", "  "))
		if err := os.WriteFile(os.Args[2], append(out, '\n'), 0o644); err != nil {
			die("%v", err)
		}
	case "check2":
		check2(os.Args[2])
	default:
		die("usage: interest-vectors gen|check|gen2|check2 FILE")
	}
}
