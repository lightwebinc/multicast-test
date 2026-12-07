// Command interest-vectors writes and checks the BRC-223 conformance corpus
// (../vectors/multicast-interest-v1.json) with the reference implementation,
// shard-common's interest package.
//
//	go run . gen ../vectors/multicast-interest-v1.json
//	go run . check ../vectors/multicast-interest-v1.json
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
	Held     []string       `json:"heldTopics,omitempty"`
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

func tlvs(area []byte) []any {
	out := []any{}
	for _, t := range must(interest.ParseTLVs(area)) {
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
		return headerFields(h), b, nil // the header test vector sets fields a real RESYNC leaves zero
	case "scope":
		s, err := interest.ParseScope(b)
		if err != nil {
			return nil, nil, err
		}
		gen := s.Generation()
		groups := []any{}
		for _, g := range s.Groups() {
			groups = append(groups, fmt.Sprintf("%04x", g))
		}
		example := topic("tm_example")
		return map[string]any{
			"domain": int(s.Domain()), "shardBits": int(s.ShardBits()), "all": s.All(), "generationId": hex.EncodeToString(gen[:]),
			"groups": groups, "scopeGen": fmt.Sprintf("%08x", s.Gen()),
			"groupOfTmExample": fmt.Sprintf("%04x", s.GroupOf(example)), "containsTmExample": s.Contains(example),
		}, s.Value(), nil
	case "delivery":
		d, err := interest.ParseDelivery(b)
		if err != nil {
			return nil, nil, err
		}
		again, err := d.AppendValue(nil)
		return map[string]any{"kind": int(d.Kind), "encoding": int(d.Encoding), "address": d.Addr.String(), "port": int(d.Port)}, again, err
	}
	return nil, nil, fmt.Errorf("unknown kind %q", kind)
}

func build() corpus {
	example, second, third := topic("tm_example"), topic("tm_second"), topic("tm_third")
	delivery := must((&interest.Delivery{Kind: 1, Encoding: interest.EncodeRecords, Addr: netip.MustParseAddr("2001:db8::10"), Port: 9171}).AppendValue(nil))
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
	}
	c := corpus{
		ID: "transport.multicast-interest-v1", Version: "1.0.0", License: "Apache-2.0", By: "Lightweb Inc.",
		Name:      "Multicast topic interest: the header, ANNOUNCE, DIGEST, ACK and RESYNC, extensions, the delivered scope and delivery addresses",
		Note:      "Bytes come from the reference encoders. Every field they encode is recorded, so an implementation of the BRC text can rebuild each datagram. Vectors marked printedInTheText are the BRC's own test vectors, asserted byte for byte.",
		Reference: "github.com/lightwebinc/shard-common@v0.29.0",
		Standard: map[string]string{
			"repository": "https://github.com/bsv-blockchain/BRCs", "pullRequest": "391",
			"commit": "8c1a7f4d", "path": "transactions/0223.md", "status": "proposed as BRC-223; not merged",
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
		c.Vectors = append(c.Vectors, vector{ID: it.id, Clause: it.clause, Kind: it.kind, Fields: fields, Hex: hex.EncodeToString(it.bytes), FromText: it.text, Held: held[it.id]})
	}
	announce := items[1].bytes
	digest := items[8].bytes
	ack := items[2].bytes
	mutate := func(b []byte, at int, v byte) []byte { c := bytes.Clone(b); c[at] = v; return c }
	count := func(b []byte, n byte) []byte { return mutate(b, 13, n) }
	for _, bad := range []struct {
		id, clause, kind, why string
		bytes                 []byte
	}{
		{"brc223.reject.short", "Header", "resync", "39 bytes: shorter than the header", items[15].bytes[:39]},
		{"brc223.reject.magic", "Header", "resync", "the first byte of the magic is changed", mutate(items[15].bytes, 0, 0xE4)},
		{"brc223.reject.protocol-version", "Header", "resync", "ProtoVer is not 0x02BF", mutate(items[15].bytes, 5, 0xBE)},
		{"brc223.reject.message-type", "Header", "resync", "MsgType 0x54 is not an interest message", mutate(items[15].bytes, 6, 0x54)},
		{"brc223.reject.digest-short", "DIGEST", "digest", "87 bytes: a DIGEST shorter than 88 bytes", digest[:87]},
		{"brc223.reject.announce-count", "ANNOUNCE", "announce", "Count 2 with one record: Count x 38 exceeds the bytes after the header", count(announce[:78], 2)},
		{"brc223.reject.announce-extension-length", "ANNOUNCE", "announce", "the record's ExtLen runs past the end of the datagram", announce[:len(announce)-1]},
		{"brc223.reject.ack-body-short", "ACK", "ack", "result 0 with 99 bytes: the body is not whole", ack[:99]},
		{"brc223.reject.ack-statuses", "ACK", "ack", "Count 2 with one status", count(ack, 2)},
	} {
		if _, _, err := describe(bad.kind, bad.bytes); err == nil {
			die("%s: the reference decoder accepts it", bad.id)
		}
		c.Invalid = append(c.Invalid, invalid{ID: bad.id, Clause: bad.clause, Kind: bad.kind, Hex: hex.EncodeToString(bad.bytes), Why: bad.why})
	}
	return c
}

func main() {
	if len(os.Args) != 3 {
		die("usage: interest-vectors gen|check FILE")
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
			fmt.Printf("reference %s decodes to the corpus fields and encodes to the same bytes\n", v.ID)
		}
		for _, v := range c.Invalid {
			if _, _, err := describe(v.Kind, must(hex.DecodeString(v.Hex))); err == nil {
				die("%s: accepted", v.ID)
			}
			fmt.Printf("reference %s rejected\n", v.ID)
		}
		fmt.Printf("reference: %d vectors and %d rejects agree with shard-common\n", len(c.Vectors), len(c.Invalid))
	default:
		die("usage: interest-vectors gen|check FILE")
	}
}
