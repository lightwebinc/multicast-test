package main

// The version 2 corpus (../vectors/multicast-interest-v2.json): wire version
// 1 of topic interest. The brc223.v1 vectors are signed mode (the signature
// extension 0x87, a BRC-77 signature made to anyone, and result 7), as the
// BRC-223 amendment for wire version 1 offers it. The postage vectors are
// this implementation's admission by proof, which is not part of BRC-223:
// the terms extension 0x06, the proof extension 0x88, the PROOF message 0x54,
// statuses 0x07 to 0x09 and note 0x83, and what a version 0 peer is told
// when it meets them.
//
//	go run . gen2 ../vectors/multicast-interest-v2.json
//	go run . check2 ../vectors/multicast-interest-v2.json
//
// The proof objects are not made here: the carrier and the sheet are the
// topic interest case of bcommon's Internet Postage vectors, copied byte for
// byte and checked against that file. Signatures are made with a fixed key
// id, so gen gives the same bytes every time; bcommon's interestsig, the
// check a hop runs, verifies each one.

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bcommon/door"
	"github.com/lightwebinc/bcommon/interestsig"
	"github.com/lightwebinc/shard-common/interest"
)

const (
	bcommonModule = "github.com/lightwebinc/bcommon"
	postageFile   = "testdata/vectors/postage-v1.json"
	sheetCase     = "interest sheet"
	carrierCase   = "interest: pass on a held sheet"
)

// object is a proof object or a proof value the corpus carries, with what
// can be read from it.
type object struct {
	Case     string `json:"case"`
	Hex      string `json:"hex"`
	SHA256   string `json:"sha256,omitempty"`
	Txid     string `json:"txid"`
	Spends   string `json:"spends,omitempty"`
	Sequence *int64 `json:"sequence,omitempty"`
	LockTime *int64 `json:"lockTime,omitempty"`
	Outputs  *int   `json:"outputs,omitempty"`
	Value    *int64 `json:"value,omitempty"`
}

type objects struct {
	Source       string `json:"source"`
	SourceSHA256 string `json:"sourceSha256"`
	MinterKey    string `json:"minterIdentity"`
	DoorKey      string `json:"doorIdentity"`
	StampValue   int64  `json:"stampValue"`
	Sheet        object `json:"sheet"`
	Carrier      object `json:"carrier"`
}

type corpus2 struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	WireVersion int               `json:"wireVersion"`
	Note        string            `json:"note"`
	Reference   map[string]string `json:"reference_impl"`
	Standard    map[string]string `json:"standardSource"`
	Companion   string            `json:"companion"`
	License     string            `json:"license"`
	By          string            `json:"contributor"`
	Topics      map[string]string `json:"topics"`
	Objects     objects           `json:"objects"`
	Vectors     []vector          `json:"vectors"`
	Invalid     []invalid         `json:"invalid"`
}

// postage reads bcommon's vector file from the module the build uses.
func postage() (raw []byte, sheet, carrier []byte, stamp map[string]any, minter, doorID string, ref string) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}} {{.Version}}", bcommonModule).Output()
	if err != nil {
		die("go list %s: %v", bcommonModule, err)
	}
	dir, ver, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	raw = must(os.ReadFile(dir + "/" + postageFile))
	var p struct {
		MinterIdentityHex string `json:"minterIdentityHex"`
		DoorIdentityHex   string `json:"doorIdentityHex"`
		Sheets            []struct {
			Name     string `json:"name"`
			ProofHex string `json:"proofHex"`
		} `json:"sheets"`
		OnSheets []struct {
			Name       string         `json:"name"`
			CarrierHex string         `json:"carrierHex"`
			Stamp      map[string]any `json:"stamp"`
		} `json:"onSheets"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		die("%s: %v", postageFile, err)
	}
	for _, s := range p.Sheets {
		if s.Name == sheetCase {
			sheet = must(hex.DecodeString(s.ProofHex))
		}
	}
	for _, s := range p.OnSheets {
		if s.Name == carrierCase {
			carrier, stamp = must(hex.DecodeString(s.CarrierHex)), s.Stamp
		}
	}
	if sheet == nil || carrier == nil {
		die("%s: the topic interest cases are missing", postageFile)
	}
	return raw, sheet, carrier, stamp, p.MinterIdentityHex, p.DoorIdentityHex, bcommonModule + "@" + ver
}

func reversed(b []byte) []byte { c := bytes.Clone(b); slices.Reverse(c); return c }

func txid(raw []byte) string {
	a := sha256.Sum256(raw)
	b := sha256.Sum256(a[:])
	return hex.EncodeToString(reversed(b[:]))
}

// readObjects describes the sheet and the carrier and checks them against
// what the postage vectors say of them.
func readObjects() objects {
	raw, sheet, carrier, stamp, minter, doorID, ref := postage()
	sum := sha256.Sum256(raw)
	o := objects{Source: ref + " " + postageFile, SourceSHA256: hex.EncodeToString(sum[:]), MinterKey: minter, DoorKey: doorID}
	// A sheet object is Atomic BEEF (BRC-95): the prefix 0x01010101, the
	// subject's txid in internal byte order, then BEEF (BRC-62/74).
	if len(sheet) < 36 || !bytes.Equal(sheet[:4], []byte{1, 1, 1, 1}) {
		die("the sheet is not Atomic BEEF")
	}
	sheetID := hex.EncodeToString(reversed(sheet[4:36]))
	if sheetID != stamp["sheetTxid"] {
		die("the sheet's subject %s is not the stamp's sheet %v", sheetID, stamp["sheetTxid"])
	}
	h := sha256.Sum256(sheet)
	o.Sheet = object{Case: "sheets: " + sheetCase, Hex: hex.EncodeToString(sheet), SHA256: hex.EncodeToString(h[:]), Txid: sheetID}

	tx := must(transaction.NewTransactionFromBytes(carrier))
	if len(tx.Inputs) != 1 || len(tx.Outputs) != 1 {
		die("the carrier has %d inputs and %d outputs", len(tx.Inputs), len(tx.Outputs))
	}
	in := tx.Inputs[0]
	id := txid(carrier)
	if id != stamp["carrier"] {
		die("the carrier's txid %s is not the stamp's carrier %v", id, stamp["carrier"])
	}
	seq, lock, n, val := int64(in.SequenceNumber), int64(tx.LockTime), len(tx.Outputs), int64(tx.Outputs[0].Satoshis)
	o.StampValue = int64(stamp["value"].(float64))
	o.Carrier = object{Case: "onSheets: " + carrierCase, Hex: hex.EncodeToString(carrier), Txid: id,
		Spends: fmt.Sprintf("%s:%d", in.SourceTXID.String(), in.SourceTxOutIndex), Sequence: &seq, LockTime: &lock, Outputs: &n, Value: &val}
	if o.Carrier.Spends != fmt.Sprintf("%s:%d", sheetID, int(stamp["vout"].(float64))) {
		die("the carrier spends %s, not the stamp", o.Carrier.Spends)
	}
	return o
}

// The announcing program's key: the minter of the postage vectors, so the
// key that signs is the key the stamps were minted by.
var minterKey = func() *ec.PrivateKey {
	k, _ := ec.PrivateKeyFromBytes(bytes.Repeat([]byte{0x42}, 32))
	return k
}()

// sign makes the BRC-77 signature to anyone that message.Sign makes, with
// the key id given instead of a random one. ECDSA here is RFC 6979, so the
// bytes are fixed.
func sign(signed []byte, label string) []byte {
	keyID := sha256.Sum256([]byte("brc223 v2 corpus key id " + label))
	_, anyone := ec.PrivateKeyFromBytes([]byte{1})
	child := must(minterKey.DeriveChild(anyone, "2-message signing-"+base64.StdEncoding.EncodeToString(keyID[:])))
	h := sha256.Sum256(signed)
	der := must(must(child.Sign(h[:])).ToDER())
	out := append([]byte{0x42, 0x42, 0x33, 0x01}, minterKey.PubKey().Compressed()...)
	out = append(out, 0)
	out = append(out, keyID[:]...)
	return append(out, der...)
}

// signed appends the signature extension to a message encoded whole.
func signed(b []byte, label string) []byte { return interest.AppendSignature(b, sign(b, label)) }

// area returns a message's own extension area and the message decoded.
func area(b []byte) ([]byte, error) {
	h, err := interest.DecodeHeader(b)
	if err != nil {
		return nil, err
	}
	switch h.Type {
	case interest.MsgAnnounce:
		m, err := interest.DecodeAnnounce(b)
		if err != nil {
			return nil, err
		}
		return m.Ext, nil
	case interest.MsgDigest:
		m, err := interest.DecodeDigest(b)
		if err != nil {
			return nil, err
		}
		return m.Ext, nil
	case interest.MsgProof:
		m, err := interest.DecodeProof(b)
		if err != nil {
			return nil, err
		}
		return m.Ext, nil
	}
	return nil, fmt.Errorf("%w: a message of type 0x%02x carries no signature", interest.ErrType, h.Type)
}

// signatureOf checks a datagram's signature as a version 1 hop does:
// SplitSignature, then interestsig.Verify. It returns the signed length and
// the signer's key.
func signatureOf(b []byte) (int, []byte, error) {
	ext, err := area(b)
	if err != nil {
		return 0, nil, err
	}
	sd, sig, _, err := interest.SplitSignature(b, ext)
	if err != nil {
		return 0, nil, err
	}
	if sig == nil {
		return 0, nil, fmt.Errorf("unsigned")
	}
	key, err := interestsig.Verify(sd, sig)
	return len(sd), key, err
}

// sigFields records a signature's parts, when the message has one of the
// shape a hop takes. Whether it verifies is checked apart.
func sigFields(f map[string]any, b, ext []byte) {
	sd, sig, _, err := interest.SplitSignature(b, ext)
	if err != nil || sig == nil {
		return
	}
	if _, err := interestsig.SignerKey(sig); err != nil {
		return
	}
	f["signature"] = map[string]any{
		"signedLength": len(sd), "signerKey": hex.EncodeToString(sig[4:37]),
		"keyId": hex.EncodeToString(sig[38:70]), "derHex": hex.EncodeToString(sig[70:]),
	}
}

func termsFields(v []byte) (map[string]any, error) {
	t, err := door.ParseTerms(v)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"version": int(v[0]), "door": hex.EncodeToString(t.Door[:]), "accepts": int(t.Accepts), "requires": int(t.Requires),
		"flags": int(t.Flags), "floor": int64(t.Floor), "period": int64(t.Period), "maxAge": int64(t.MaxAge),
		"maxObject": int64(t.MaxObject), "lanePort": int(t.LanePort),
	}, nil
}

// describe2 is describe for wire version 1: DIGEST has an extension area, a
// message's signature and a record's proof are read out, an ACK's terms
// parsed, and PROOF is a message.
func describe2(kind string, b []byte) (map[string]any, []byte, error) {
	switch kind {
	case "proof":
		m, err := interest.DecodeProof(b)
		if err != nil {
			return nil, nil, err
		}
		f := headerFields(m.Header)
		f["kind"], f["total"], f["offset"] = int(m.Kind), int64(m.Total), int64(m.Offset)
		f["hash"], f["pieceLen"], f["extensions"] = hex.EncodeToString(m.Hash[:]), len(m.Piece), tlvs(m.Ext)
		sigFields(f, b, m.Ext)
		again, err := m.Append(nil)
		return f, again, err
	case "terms":
		f, err := termsFields(b)
		return f, b[:min(len(b), door.TermsLen)], err
	}
	f, again, err := describe(kind, b)
	if err != nil {
		return nil, nil, err
	}
	switch kind {
	case "announce":
		m := must(interest.DecodeAnnounce(b))
		for i, r := range m.Records {
			parsed, err := interest.ParseTLVs(r.Ext)
			if err != nil {
				continue
			}
			if v, ok := interest.FindTLV(parsed, interest.ExtProof); ok && len(v) > 0 {
				p := map[string]any{"kind": int(v[0])}
				if v[0] == interest.ProofCarrier {
					p["carrierTxid"] = txid(v[1:])
				}
				f["records"].([]any)[i].(map[string]any)["proof"] = p
			}
		}
		sigFields(f, b, m.Ext)
	case "digest":
		m := must(interest.DecodeDigest(b))
		f["extensions"] = tlvs(m.Ext)
		sigFields(f, b, m.Ext)
	case "ack":
		m := must(interest.DecodeAck(b))
		if parsed, err := interest.ParseTLVs(m.Ext); err == nil {
			if v, ok := interest.FindTLV(parsed, interest.ExtTerms); ok {
				t, err := termsFields(v)
				if err != nil {
					return nil, nil, err
				}
				f["terms"] = t
			}
		}
	}
	return f, again, err
}

// printed are the vectors the BRC-223 wire version 1 text prints (Test
// Vector 3).
var printed = map[string]bool{"brc223.v1.digest.signed-probe": true}

func build2() corpus2 {
	obj := readObjects()
	sheet := must(hex.DecodeString(obj.Sheet.Hex))
	carrier := must(hex.DecodeString(obj.Carrier.Hex))
	example, vt := topic("tm_example"), topic("vector topic")
	var none, oneVT interest.SetDigest
	oneVT.Toggle(vt)
	sender := uint64(0x0123456789ABCDEF)
	token := uint64(0xFFC6762020336B01)
	hdr := func(ver, flags byte, seq uint64) interest.Header {
		return interest.Header{Version: ver, Flags: flags, SenderID: sender, Token: token, Seq: seq}
	}
	enc := func(m interface{ Append([]byte) ([]byte, error) }) []byte { return must(m.Append(nil)) }
	ack := func(ver byte, seq uint64, set uint32, d interest.SetDigest, st []interest.RecordStatus, ext []byte) []byte {
		return enc(&interest.Ack{Header: interest.Header{Version: ver, SenderID: sender, Token: token, Seq: seq},
			LastSeq: seq, SetCount: set, SetDigest: d, LifetimeMin: 30, LifetimeDefault: 300, LifetimeMax: 3600, Statuses: st, Ext: ext})
	}
	status := func(s interest.Status) []interest.RecordStatus { return []interest.RecordStatus{{Index: 0, Status: s}} }
	var doorKey [33]byte
	copy(doorKey[:], must(hex.DecodeString(obj.DoorKey)))
	terms := door.Terms{Door: doorKey, Accepts: door.ModeOpen | door.ModeSigned | door.ModePostage, Requires: door.ModeSigned,
		Flags: door.FlagMadeOut, Floor: 1000, Period: 3600, MaxAge: 1008, MaxObject: interest.DefaultMaxProofObject}.Bytes()
	hash := sha256.Sum256(sheet)
	piece := func(ver byte, seq uint64, from, to int) *interest.Proof {
		return &interest.Proof{Header: hdr(ver, 0, seq), Kind: interest.ObjectSheet, Total: uint32(len(sheet)), Offset: uint32(from), Hash: hash, Piece: sheet[from:to]}
	}
	const cut = 256
	recordProof := interest.AppendProof(nil, interest.ProofCarrier, carrier)

	type item struct {
		id, clause, kind string
		bytes            []byte
		held             []string
	}
	items := []item{
		{"brc223.v1.digest.signed-probe", "DIGEST; Header flags; Signed Mode", "digest",
			signed(enc(&interest.Digest{Header: hdr(1, interest.FlagProbe|interest.FlagScopeWanted, 0x2000)}), "signed probe"), []string{}},
		{"brc223.v1.ack.probe", "ACK; Versions", "ack", ack(1, 0x2000, 0, none, nil, nil), []string{}},
		{"postage.v1.digest.signed-probe-asking-terms", "implementation, not BRC-223: DIGEST; Header flags; Signed Mode; Terms", "digest",
			signed(enc(&interest.Digest{Header: hdr(1, interest.FlagProbe|interest.FlagScopeWanted|interest.FlagTermsWanted, 0x2001)}), "probe"), []string{}},
		{"postage.v1.ack.terms", "implementation, not BRC-223: ACK; Terms", "ack", ack(1, 0x2001, 0, none, nil, interest.AppendTLV(nil, interest.ExtTerms, terms)), []string{}},
		{"brc223.v1.announce.signed", "ANNOUNCE; Signed Mode", "announce",
			signed(enc(&interest.Announce{Header: hdr(1, 0, 0x2002), Records: []interest.Record{{Topic: example, Lifetime: 300}}}), "announce"), nil},
		{"postage.v1.ack.proof-required", "implementation, not BRC-223: ACK; Statuses", "ack", ack(1, 0x2002, 0, none, status(interest.StatusProofRequired), nil), []string{}},
		{"postage.v1.proof.sheet-first-piece", "implementation, not BRC-223: PROOF; Signed Mode", "proof", signed(enc(piece(1, 0x2003, 0, cut)), "first piece"), nil},
		{"postage.v1.ack.piece-taken", "implementation, not BRC-223: PROOF; ACK", "ack", ack(1, 0x2003, 0, none, nil, nil), []string{}},
		{"postage.v1.proof.sheet-finishing-piece", "implementation, not BRC-223: PROOF; Signed Mode", "proof", signed(enc(piece(1, 0x2004, cut, len(sheet))), "finishing piece"), nil},
		{"postage.v1.ack.object-kept", "implementation, not BRC-223: PROOF; ACK; Statuses", "ack", ack(1, 0x2004, 0, none, status(interest.StatusOK), nil), []string{}},
		{"postage.v1.announce.signed-with-carrier", "implementation, not BRC-223: ANNOUNCE; Proof; Signed Mode", "announce",
			signed(enc(&interest.Announce{Header: hdr(1, 0, 0x2005), Records: []interest.Record{{Topic: vt, Lifetime: 300, Ext: recordProof}}}), "carrier"), nil},
		{"postage.v1.ack.served", "implementation, not BRC-223: ACK", "ack", ack(1, 0x2005, 1, oneVT, nil, nil), []string{"vector topic"}},
		{"postage.v1.ack.proof-ending", "implementation, not BRC-223: ACK; Statuses", "ack", ack(1, 0x2006, 1, oneVT, status(interest.StatusProofEnding), nil), []string{"vector topic"}},
		{"brc223.v1.digest.signed-refresh", "DIGEST; Signed Mode", "digest",
			signed(enc(&interest.Digest{Header: hdr(1, 0, 0x2007), SetCount: 1, SetDigest: oneVT}), "refresh"), []string{"vector topic"}},
		{"brc223.v1.ack.digest-matches", "DIGEST; ACK", "ack", ack(1, 0x2007, 1, oneVT, nil, nil), []string{"vector topic"}},
		{"postage.v1.ack.proof-unknown", "implementation, not BRC-223: PROOF; ACK; Statuses", "ack", ack(1, 0x2008, 0, none, status(interest.StatusProofUnknown), nil), []string{}},
		{"postage.v1.ack.proof-refused", "implementation, not BRC-223: ACK; Statuses", "ack", ack(1, 0x2009, 0, none, status(interest.StatusProofRefused), nil), []string{}},
		{"brc223.v1.ack.signature", "ACK; Signed Mode", "ack",
			enc(&interest.Ack{Header: interest.Header{Version: 1, Result: interest.ResultSignature, SenderID: sender, Token: token, Seq: 0x2002},
				LifetimeMin: 30, LifetimeDefault: 300, LifetimeMax: 3600}), nil},
		{"postage.v1.ack.unsupported-object", "implementation, not BRC-223: PROOF; ACK; Statuses", "ack", ack(1, 0x2004, 0, none, status(interest.StatusUnsupported), nil), []string{}},
		{"postage.v0.announce.proof-extension", "implementation, not BRC-223: Versions; Extensions, the critical bit", "announce",
			enc(&interest.Announce{Header: hdr(0, 0, 0x200C), Records: []interest.Record{{Topic: example, Lifetime: 300, Ext: recordProof}}}), nil},
		{"postage.v0.ack.proof-extension-unsupported", "implementation, not BRC-223: Versions; Statuses", "ack", ack(0, 0x200C, 0, none, status(interest.StatusUnsupported), nil), []string{}},
		{"postage.v0.proof.whole-object", "implementation, not BRC-223: Versions; PROOF", "proof", enc(piece(0, 0x200D, 0, len(sheet))), nil},
		{"postage.v1.ack.version-to-a-version-0-proof", "implementation, not BRC-223: Versions; ACK", "ack",
			enc(&interest.Ack{Header: interest.Header{Version: 1, Result: interest.ResultVersion, SenderID: sender, Seq: 0x200D}}), nil},
		{"postage.v1.terms", "implementation, not BRC-223: Terms", "terms", terms, nil},
	}
	c := corpus2{
		ID: "transport.multicast-interest-v2", Version: "3.0.0", WireVersion: 1, License: "Apache-2.0", By: "Lightweb Inc.",
		Name: "Multicast topic interest, wire version 1: signed mode (brc223.v1), and this implementation's admission by proof (postage)",
		Note: "Bytes come from the reference encoders. Signatures are BRC-77 signatures made to anyone by the minter key of " +
			"the postage vectors, with a key id fixed per vector so the corpus is reproducible; a sender's key id is random. " +
			"The carrier and the sheet are bcommon's topic interest postage vectors, copied byte for byte. " +
			"The postage vectors are this implementation's admission by proof, not part of BRC-223. " +
			"The vector marked printedInTheText is the amendment's own test vector 3, asserted byte for byte. " +
			"Wire version 1 changes nothing in version 0 messages: an implementation passes both this corpus and multicast-interest-v1.json.",
		Reference: map[string]string{"wire": "github.com/lightwebinc/shard-common@" + modVersion("github.com/lightwebinc/shard-common"),
			"signatureTermsPostage": strings.Split(obj.Source, " ")[0]},
		Standard: map[string]string{"repository": "https://github.com/bsv-blockchain/BRCs", "path": "transactions/0223.md",
			"status": "BRC-223 is merged at wire version 0; the brc223.v1 vectors follow the wire version 1 amendment (signed mode), offered in pull request 405; the postage vectors are not part of BRC-223"},
		Companion: "multicast-interest-v1.json",
		Topics:    map[string]string{},
		Objects:   obj,
		Invalid:   []invalid{},
	}
	for _, name := range []string{"tm_example", "vector topic"} {
		id := topic(name)
		c.Topics[name] = hex.EncodeToString(id[:])
	}
	for _, it := range items {
		fields, _, err := describe2(it.kind, it.bytes)
		if err != nil {
			die("%s: %v", it.id, err)
		}
		var held *[]string
		if it.held != nil {
			held = &it.held
		}
		c.Vectors = append(c.Vectors, vector{ID: it.id, Clause: it.clause, Kind: it.kind, Fields: fields, Hex: hex.EncodeToString(it.bytes), Held: held, FromText: printed[it.id]})
	}

	unsignedFinish := enc(piece(1, 0x2004, cut, len(sheet)))
	announceSigned := items[4].bytes
	mutate := func(b []byte, at int, v byte) []byte { c := bytes.Clone(b); c[at] = v; return c }
	setTotal := func(b []byte, total uint32) []byte {
		c := bytes.Clone(b)
		binary.BigEndian.PutUint32(c[44:48], total)
		return c
	}
	plain := enc(&interest.Announce{Header: hdr(1, 0, 0x2002), Records: []interest.Record{{Topic: example, Lifetime: 300}}})
	sigNotLast := interest.AppendTLV(interest.AppendSignature(bytes.Clone(plain), sign(plain, "announce")), 0x7E, []byte{0xCA, 0xFE})
	sigEmpty := interest.AppendSignature(bytes.Clone(plain), nil)
	derLong := func() []byte {
		// One byte after the DER sequence: the declared length is not the rest.
		s := append(sign(plain, "announce"), 0)
		return interest.AppendSignature(bytes.Clone(plain), s)
	}()
	notAnyone := func() []byte {
		s := sign(plain, "announce")
		s[37] = 0x02
		return interest.AppendSignature(bytes.Clone(plain), s)
	}()
	otherBytes := mutate(announceSigned, 39, announceSigned[39]^0x01) // Seq changed after signing
	terms58 := terms[:door.TermsLen-1]
	terms0 := mutate(terms, 0, 0)
	for _, bad := range []struct {
		id, clause, kind, why string
		bytes                 []byte
	}{
		{"brc223.v1.reject.message-type", "Header", "announce", "MsgType 0x55 is not an interest message", mutate(announceSigned, 6, 0x55)},
		{"postage.v1.reject.proof-short", "implementation, not BRC-223: PROOF", "proof", "85 bytes: a PROOF shorter than 86 bytes", unsignedFinish[:85]},
		{"postage.v1.reject.proof-piece-past-datagram", "implementation, not BRC-223: PROOF", "proof", "PieceLen runs one byte past the end of the datagram", unsignedFinish[:len(unsignedFinish)-1]},
		{"postage.v1.reject.proof-piece-past-object", "implementation, not BRC-223: PROOF", "proof", "Offset plus PieceLen is one more than Total", setTotal(unsignedFinish, uint32(len(sheet)-1))},
		{"brc223.v1.reject.signature-not-last", "Signed Mode", "signature", "an extension follows the signature", sigNotLast},
		{"brc223.v1.reject.signature-empty", "Signed Mode", "signature", "the signature extension has length 0", sigEmpty},
		{"brc223.v1.reject.signature-der-trailing", "Signed Mode", "signature", "a byte follows the DER signature", derLong},
		{"brc223.v1.reject.signature-not-to-anyone", "Signed Mode", "signature", "byte 37 is not 0: made to a recipient, not to anyone", notAnyone},
		{"brc223.v1.reject.signature-over-other-bytes", "Signed Mode", "signature", "Seq changed after signing", otherBytes},
		{"postage.v1.reject.terms-short", "implementation, not BRC-223: Terms", "terms", "58 bytes: shorter than a version 1 terms value", terms58},
		{"postage.v1.reject.terms-version-0", "implementation, not BRC-223: Terms", "terms", "terms version 0", terms0},
	} {
		if err := reject2(bad.kind, bad.bytes); err == nil {
			die("%s: the reference accepts it", bad.id)
		}
		c.Invalid = append(c.Invalid, invalid{ID: bad.id, Clause: bad.clause, Kind: bad.kind, Hex: hex.EncodeToString(bad.bytes), Why: bad.why})
	}
	return c
}

// reject2 is nil when the reference takes the input: a decoder for a
// message or value, SplitSignature then interestsig.Verify for a signature.
func reject2(kind string, b []byte) error {
	if kind == "signature" {
		_, _, err := signatureOf(b)
		return err
	}
	_, _, err := describe2(kind, b)
	return err
}

func modVersion(path string) string {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Version}}", path).Output()
	if err != nil {
		die("go list %s: %v", path, err)
	}
	return strings.TrimSpace(string(out))
}

func check2(file string) {
	var c corpus2
	if err := json.Unmarshal(must(os.ReadFile(file)), &c); err != nil {
		die("%v", err)
	}
	if want := readObjects(); !jsonEqual(want, c.Objects) {
		die("the corpus objects are not those of %s", want.Source)
	}
	minter := must(hex.DecodeString(c.Objects.MinterKey))
	sheet := must(hex.DecodeString(c.Objects.Sheet.Hex))
	pieces := make([]byte, len(sheet))
	covered := 0
	for _, v := range c.Vectors {
		b := must(hex.DecodeString(v.Hex))
		fields, again, err := describe2(v.Kind, b)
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
		if _, ok := fields["signature"]; ok {
			n, key, err := signatureOf(b)
			if err != nil {
				die("%s: the signature does not verify: %v", v.ID, err)
			}
			if !bytes.Equal(key, minter) || n != int(fields["signature"].(map[string]any)["signedLength"].(int)) {
				die("%s: signed by another key or over other bytes", v.ID)
			}
		}
		if v.Kind == "proof" {
			m := must(interest.DecodeProof(b))
			if hex.EncodeToString(m.Hash[:]) != c.Objects.Sheet.SHA256 || int(m.Total) != len(sheet) {
				die("%s: the piece is not of the sheet", v.ID)
			}
			if m.Version >= 1 {
				copy(pieces[m.Offset:], m.Piece)
				covered += len(m.Piece)
			}
		}
		if v.Kind == "announce" {
			for _, r := range must(interest.DecodeAnnounce(b)).Records {
				if p, err := interest.ParseTLVs(r.Ext); err == nil {
					if val, ok := interest.FindTLV(p, interest.ExtProof); ok && hex.EncodeToString(val[1:]) != c.Objects.Carrier.Hex {
						die("%s: the proof is not the carrier", v.ID)
					}
				}
			}
		}
		fmt.Printf("reference %s decodes to the corpus fields and encodes to the same bytes\n", v.ID)
	}
	if covered != len(sheet) || !bytes.Equal(pieces, sheet) {
		die("the version 1 PROOF pieces do not make the sheet")
	}
	fmt.Printf("reference: %d answers of the corpus are what interest.Receiver answers\n", trace(c))
	for _, v := range c.Invalid {
		if reject2(v.Kind, must(hex.DecodeString(v.Hex))) == nil {
			die("%s: accepted", v.ID)
		}
		fmt.Printf("reference %s rejected\n", v.ID)
	}
	fmt.Printf("reference: %d vectors and %d rejects agree with shard-common, bcommon interestsig and door, and the postage vectors\n", len(c.Vectors), len(c.Invalid))
}

func jsonEqual(a, b any) bool { return bytes.Equal(must(json.Marshal(a)), must(json.Marshal(b))) }
