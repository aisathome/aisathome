// SPDX-License-Identifier: Apache-2.0
package manifest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// The signature is OpenSSH's (PROTOCOL.sshsig), made with `ssh-keygen -Y sign -n aisathome-release`
// by an Ed25519 key, so that anyone can check a release by hand with ssh-keygen (on Linux, and in
// Windows' own OpenSSH client):
//
//	ssh-keygen -Y verify -f allowed_signers -I aisathome-release -n aisathome-release -s MANIFEST.sig < MANIFEST
//
// This file checks the same signature with the standard library only.
const (
	// Namespace is the signature's namespace (ssh-keygen -n): a signature made for anything else does
	// not count.
	Namespace = "aisathome-release"
	// Principal is the name the release keys have in allowed_signers (ssh-keygen -I).
	Principal = "aisathome-release"
	// NumTrusted is how many release keys the node trusts: the current one and a spare kept apart.
	NumTrusted = 2
)

const (
	sigMagic   = "SSHSIG"
	sigVersion = 1
	keyType    = "ssh-ed25519"
	armorBegin = "-----BEGIN SSH SIGNATURE-----"
	armorEnd   = "-----END SSH SIGNATURE-----"
	maxSig     = 4 << 10
)

// ErrBadSignature: the signature is not a good one by a trusted key over these bytes.
var ErrBadSignature = errors.New("release manifest: bad signature")

//go:embed allowed_signers
var allowedSigners []byte

var trusted = sync.OnceValues(func() ([]ed25519.PublicKey, error) { return ParseAllowedSigners(allowedSigners) })

// Trusted returns the release keys built into this program (allowed_signers in this package).
func Trusted() ([]ed25519.PublicKey, error) { return trusted() }

// ParseAllowedSigners reads an OpenSSH allowed_signers file holding release keys: each line that is not
// empty or a comment is `aisathome-release namespaces="aisathome-release" ssh-ed25519 <base64> [comment]`.
// Any other line is an error, so a key cannot be added by accident under another name or namespace.
func ParseAllowedSigners(b []byte) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 4 || f[0] != Principal || f[1] != `namespaces="`+Namespace+`"` || f[2] != keyType {
			return nil, fmt.Errorf("allowed_signers line %d: want %s namespaces=\"%s\" %s <key>", i+1, Principal, Namespace, keyType)
		}
		blob, err := base64.StdEncoding.DecodeString(f[3])
		if err != nil {
			return nil, fmt.Errorf("allowed_signers line %d: %v", i+1, err)
		}
		k, err := parseKey(blob)
		if err != nil {
			return nil, fmt.Errorf("allowed_signers line %d: %v", i+1, err)
		}
		for _, o := range keys {
			if o.Equal(k) {
				return nil, fmt.Errorf("allowed_signers line %d: the same key twice", i+1)
			}
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// Verify checks sig (MANIFEST.sig, armored) over msg (MANIFEST's exact bytes) against keys and returns
// the key that made it.
func Verify(msg, sig []byte, keys []ed25519.PublicKey) (ed25519.PublicKey, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: no trusted keys", ErrBadSignature)
	}
	if len(sig) > maxSig {
		return nil, fmt.Errorf("%w: %d bytes is too long", ErrBadSignature, len(sig))
	}
	blob, err := unarmor(sig)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	s, err := parseSig(blob)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	var known bool
	for _, k := range keys {
		known = known || k.Equal(s.key)
	}
	if !known {
		return nil, fmt.Errorf("%w: made by a key that is not a release key", ErrBadSignature)
	}
	if s.namespace != Namespace {
		return nil, fmt.Errorf("%w: namespace %q, not %q", ErrBadSignature, s.namespace, Namespace)
	}
	var h []byte
	switch s.hash {
	case "sha512":
		d := sha512.Sum512(msg)
		h = d[:]
	case "sha256":
		d := sha256.Sum256(msg)
		h = d[:]
	default:
		return nil, fmt.Errorf("%w: hash %q", ErrBadSignature, s.hash)
	}
	if !ed25519.Verify(s.key, signedData(s.namespace, s.reserved, s.hash, h), s.sig) {
		return nil, ErrBadSignature
	}
	return s.key, nil
}

type sshsig struct {
	key                       ed25519.PublicKey
	namespace, reserved, hash string
	sig                       []byte
}

// signedData is what the key signs: the magic, then namespace, reserved, hash algorithm and the
// message's hash, each as an SSH string.
func signedData(namespace, reserved, hash string, h []byte) []byte {
	var b bytes.Buffer
	b.WriteString(sigMagic)
	for _, s := range [][]byte{[]byte(namespace), []byte(reserved), []byte(hash), h} {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(s)))
		b.Write(s)
	}
	return b.Bytes()
}

func unarmor(b []byte) ([]byte, error) {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), "\n")
	if len(lines) < 3 || lines[0] != armorBegin || lines[len(lines)-1] != armorEnd {
		return nil, errors.New("not an SSH signature")
	}
	return base64.StdEncoding.DecodeString(strings.Join(lines[1:len(lines)-1], ""))
}

// reader reads SSH wire format: uint32 lengths, then that many bytes.
type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || n > len(r.b) {
		r.err = errors.New("truncated")
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) uint32() uint32 {
	v := r.take(4)
	if v == nil {
		return 0
	}
	return binary.BigEndian.Uint32(v)
}

func (r *reader) str() []byte {
	n := r.uint32()
	if r.err == nil && n > uint32(len(r.b)) {
		r.err = errors.New("truncated")
		return nil
	}
	return r.take(int(n))
}

func (r *reader) end() error {
	if r.err == nil && len(r.b) != 0 {
		r.err = errors.New("trailing bytes")
	}
	return r.err
}

func parseSig(blob []byte) (sshsig, error) {
	r := &reader{b: blob}
	if string(r.take(len(sigMagic))) != sigMagic || r.err != nil {
		return sshsig{}, errors.New("not an SSH signature")
	}
	if v := r.uint32(); r.err == nil && v != sigVersion {
		return sshsig{}, fmt.Errorf("signature version %d", v)
	}
	pub, ns, res, hash, sig := r.str(), r.str(), r.str(), r.str(), r.str()
	if err := r.end(); err != nil {
		return sshsig{}, err
	}
	key, err := parseKey(pub)
	if err != nil {
		return sshsig{}, err
	}
	sr := &reader{b: sig}
	typ, raw := sr.str(), sr.str()
	if err := sr.end(); err != nil {
		return sshsig{}, err
	}
	if string(typ) != keyType || len(raw) != ed25519.SignatureSize {
		return sshsig{}, fmt.Errorf("signature type %q", typ)
	}
	return sshsig{key: key, namespace: string(ns), reserved: string(res), hash: string(hash), sig: raw}, nil
}

func parseKey(blob []byte) (ed25519.PublicKey, error) {
	r := &reader{b: blob}
	typ, raw := r.str(), r.str()
	if err := r.end(); err != nil {
		return nil, err
	}
	if string(typ) != keyType || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("key type %q: only %s", typ, keyType)
	}
	return ed25519.PublicKey(bytes.Clone(raw)), nil
}
