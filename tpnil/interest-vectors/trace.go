package main

// The trace replays the corpus through a real receiver (shard-common's
// interest.Receiver), so each ACK in the corpus is the answer the reference
// gives to the datagram before it, and not only bytes the encoder can make.
// The authorizer here is the smallest one the scenario needs: it checks
// signatures with bcommon's interestsig, asks for a proof for every topic past
// the quota (0), takes any proof and any object, and offers the corpus terms.
// The postage check itself is bcommon's, traced by its own vectors. The
// postage vectors are this implementation's, not part of BRC-223.

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"time"

	"github.com/lightwebinc/bcommon/interestsig"
	"github.com/lightwebinc/shard-common/interest"
)

type tracePolicy struct{}

func (tracePolicy) Identify(netip.AddrPort) (string, bool)        { return "p", true }
func (tracePolicy) Scope(string) *interest.Scope                  { return nil }
func (tracePolicy) Bound(string, interest.TopicID) interest.Bound { return interest.BoundQuota }
func (tracePolicy) Quota(string) int                              { return 0 }

type traceAuth struct{ terms []byte }

func (traceAuth) Verify(_ string, _ netip.AddrPort, signed, sig []byte) ([]byte, bool) {
	if sig == nil {
		return nil, false
	}
	key, err := interestsig.Verify(signed, sig)
	return key, err == nil
}

func (traceAuth) Admit(_ string, _ []byte, _ interest.TopicID, proof []byte) interest.Status {
	if len(proof) == 0 {
		return interest.StatusProofRequired
	}
	return interest.StatusOK
}

func (traceAuth) Object(string, []byte, byte, []byte) interest.Status { return interest.StatusOK }
func (a traceAuth) Terms(string) []byte                               { return a.terms }

// withToken sets a datagram's token, signing it again when it was signed.
func withToken(b []byte, tok uint64, label string) []byte {
	ext, err := area(b)
	if err != nil {
		die("trace: %v", err)
	}
	sd, sig, _, err := interest.SplitSignature(b, ext)
	if err != nil {
		die("trace: %v", err)
	}
	out := bytes.Clone(sd)
	binary.BigEndian.PutUint64(out[24:32], tok)
	if sig == nil {
		return out
	}
	return signed(out, label)
}

// traceFields is what an answer must share with the corpus ACK: all but the
// token, which is the receiver's own.
func traceFields(b []byte) string {
	f, _, err := describe2("ack", b)
	if err != nil {
		die("trace: the receiver's answer does not decode: %v", err)
	}
	delete(f, "token")
	return string(must(json.Marshal(f)))
}

func trace(c corpus2) int {
	byID := map[string][]byte{}
	for _, v := range c.Vectors {
		byID[v.ID] = must(hex.DecodeString(v.Hex))
	}
	src := netip.MustParseAddrPort("[2001:db8::20]:9170")
	now := time.Unix(1_800_000_000, 0)
	steps := 0
	run := func(r *interest.Receiver, send, label, answer string, exact bool) {
		pkt := byID[send]
		if label == "tampered" {
			pkt = bytes.Clone(pkt)
		}
		out := r.Handle(src, pkt, now)
		if a, err := interest.DecodeAck(out); err == nil && a.Result == interest.ResultToken {
			pkt = withToken(pkt, a.Token, label)
			if label == "tampered" {
				pkt[40] ^= 0x01 // the topic changed after signing
			}
			out = r.Handle(src, pkt, now)
		}
		want := byID[answer]
		if exact {
			if !bytes.Equal(out, want) {
				die("trace: %s answered %x, not %s", send, out, answer)
			}
		} else if got, w := traceFields(out), traceFields(want); got != w {
			die("trace: %s answered\n %s\nnot %s\n %s", send, got, answer, w)
		}
		steps++
	}
	terms := must(hex.DecodeString(c.vector("postage.v1.terms").Hex))
	signedHop := interest.NewReceiver(interest.ReceiverConfig{Policy: tracePolicy{}, Authorizer: traceAuth{terms: terms}})
	for _, s := range [][3]string{
		{"brc223.v1.digest.signed-probe", "signed probe", "brc223.v1.ack.probe"},
		{"postage.v1.digest.signed-probe-asking-terms", "probe", "postage.v1.ack.terms"},
		{"brc223.v1.announce.signed", "announce", "postage.v1.ack.proof-required"},
		{"postage.v1.proof.sheet-first-piece", "first piece", "postage.v1.ack.piece-taken"},
		{"postage.v1.proof.sheet-finishing-piece", "finishing piece", "postage.v1.ack.object-kept"},
		{"postage.v1.announce.signed-with-carrier", "carrier", "postage.v1.ack.served"},
	} {
		run(signedHop, s[0], s[1], s[2], false)
	}
	run(signedHop, "brc223.v1.digest.signed-refresh", "refresh", "brc223.v1.ack.digest-matches", false)
	openHop := interest.NewReceiver(interest.ReceiverConfig{Policy: tracePolicy{}})
	run(openHop, "postage.v0.announce.proof-extension", "", "postage.v0.ack.proof-extension-unsupported", false)
	run(openHop, "postage.v0.proof.whole-object", "", "postage.v1.ack.version-to-a-version-0-proof", true)
	noObjects := interest.NewReceiver(interest.ReceiverConfig{Policy: tracePolicy{}})
	run(noObjects, "postage.v1.proof.sheet-finishing-piece", "finishing piece", "postage.v1.ack.unsupported-object", false)
	badSig := interest.NewReceiver(interest.ReceiverConfig{Policy: tracePolicy{}, Authorizer: traceAuth{}})
	run(badSig, "brc223.v1.announce.signed", "tampered", "brc223.v1.ack.signature", false)
	return steps
}

func (c corpus2) vector(id string) vector {
	for _, v := range c.Vectors {
		if v.ID == id {
			return v
		}
	}
	die("no vector %s", id)
	return vector{}
}
