// SPDX-License-Identifier: Apache-2.0
package manifest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A signature made by ssh-keygen, kept in testdata (its private key was thrown away).
func TestVerifyVector(t *testing.T) {
	keys, err := ParseAllowedSigners(readFile(t, "testdata/allowed_signers"))
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys %v, %v", keys, err)
	}
	msg, sig := readFile(t, "testdata/msg"), readFile(t, "testdata/msg.sig")
	if k, err := Verify(msg, sig, keys); err != nil || !k.Equal(keys[0]) {
		t.Fatalf("Verify: %v", err)
	}
	if _, err := Verify(append(bytes.Clone(msg), 'x'), sig, keys); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("changed message: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := Verify(msg, sig, []ed25519.PublicKey{other}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("untrusted key: %v", err)
	}
	if _, err := Verify(msg, sig, nil); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("no keys: %v", err)
	}
}

// goSign makes an SSHSIG the way ssh-keygen does; edit changes the blob before it is armored.
func goSign(priv ed25519.PrivateKey, msg []byte, ns, hash string, edit func([]byte) []byte) []byte {
	var h []byte
	switch hash {
	case "sha256":
		d := sha256.Sum256(msg)
		h = d[:]
	default:
		d := sha512.Sum512(msg)
		h = d[:]
	}
	str := func(b *bytes.Buffer, s []byte) {
		_ = binary.Write(b, binary.BigEndian, uint32(len(s)))
		b.Write(s)
	}
	var pub, sig, blob bytes.Buffer
	str(&pub, []byte(keyType))
	str(&pub, priv.Public().(ed25519.PublicKey))
	str(&sig, []byte(keyType))
	str(&sig, ed25519.Sign(priv, signedData(ns, "", hash, h)))
	blob.WriteString(sigMagic)
	_ = binary.Write(&blob, binary.BigEndian, uint32(sigVersion))
	for _, s := range [][]byte{pub.Bytes(), []byte(ns), nil, []byte(hash), sig.Bytes()} {
		str(&blob, s)
	}
	b := blob.Bytes()
	if edit != nil {
		b = edit(b)
	}
	enc := base64.StdEncoding.EncodeToString(b)
	var out strings.Builder
	out.WriteString(armorBegin + "\n")
	for len(enc) > 70 {
		out.WriteString(enc[:70] + "\n")
		enc = enc[70:]
	}
	out.WriteString(enc + "\n" + armorEnd + "\n")
	return []byte(out.String())
}

func TestVerifyForms(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keys := []ed25519.PublicKey{pub}
	msg := []byte("a manifest\n")
	for _, c := range []struct {
		name string
		sig  []byte
		ok   bool
	}{
		{"sha512", goSign(priv, msg, Namespace, "sha512", nil), true},
		{"sha256", goSign(priv, msg, Namespace, "sha256", nil), true},
		{"CRLF armor", bytes.ReplaceAll(goSign(priv, msg, Namespace, "sha512", nil), []byte("\n"), []byte("\r\n")), true},
		{"other namespace", goSign(priv, msg, "file", "sha512", nil), false},
		{"other hash name", goSign(priv, msg, Namespace, "md5", nil), false},
		{"trailing bytes", goSign(priv, msg, Namespace, "sha512", func(b []byte) []byte { return append(b, 0) }), false},
		{"truncated", goSign(priv, msg, Namespace, "sha512", func(b []byte) []byte { return b[:len(b)-1] }), false},
		{"version 2", goSign(priv, msg, Namespace, "sha512", func(b []byte) []byte { b[9] = 2; return b }), false},
		{"not armored", []byte("hello"), false},
		{"empty", nil, false},
	} {
		_, err := Verify(msg, c.sig, keys)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
		if err != nil && !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: %v is not ErrBadSignature", c.name, err)
		}
	}
}

// sshKeygen is ssh-keygen, or a skip where it is missing (it must be there in CI: the format's check).
func sshKeygen(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("ssh-keygen")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI needs ssh-keygen for this test")
		}
		t.Skip("no ssh-keygen")
	}
	return p
}

// The node and ssh-keygen agree both ways: on what ssh-keygen signs, and on what goSign signs.
func TestSSHKeygenAgrees(t *testing.T) {
	kg := sshKeygen(t)
	dir := t.TempDir()
	run := func(stdin []byte, args ...string) error {
		cmd := exec.Command(kg, args...)
		cmd.Dir = dir
		cmd.Stdin = bytes.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("ssh-keygen %v: %s", args, out)
		}
		return err
	}
	key := filepath.Join(dir, "k")
	if err := run(nil, "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", key); err != nil {
		t.Fatal(err)
	}
	pubLine := strings.Fields(string(readFile(t, key+".pub")))
	signers := []byte(Principal + ` namespaces="` + Namespace + `" ` + pubLine[0] + " " + pubLine[1] + " test\n")
	if err := os.WriteFile(filepath.Join(dir, "allowed_signers"), signers, 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := ParseAllowedSigners(signers)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte(sampleManifest)
	if err := os.WriteFile(filepath.Join(dir, Name), msg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(nil, "-Y", "sign", "-q", "-f", key, "-n", Namespace, Name); err != nil {
		t.Fatal(err)
	}
	sig := readFile(t, filepath.Join(dir, SigName))
	if _, err := Verify(msg, sig, keys); err != nil {
		t.Fatalf("ssh-keygen's signature: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, SigName)); err != nil { // ssh-keygen does not overwrite it
		t.Fatal(err)
	}
	if err := run(nil, "-Y", "sign", "-q", "-f", key, "-n", "file", Name); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(msg, readFile(t, filepath.Join(dir, SigName)), keys); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("another namespace: %v", err)
	}

	// goSign's form is what ssh-keygen -Y verify accepts, the check a volunteer runs by hand.
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	var blob bytes.Buffer
	for _, s := range [][]byte{[]byte(keyType), pub} {
		_ = binary.Write(&blob, binary.BigEndian, uint32(len(s)))
		blob.Write(s)
	}
	goSigners := Principal + ` namespaces="` + Namespace + `" ssh-ed25519 ` + base64.StdEncoding.EncodeToString(blob.Bytes()) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go_signers"), []byte(goSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sig"), goSign(priv, msg, Namespace, "sha512", nil), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(msg, "-Y", "verify", "-f", "go_signers", "-I", Principal, "-n", Namespace, "-s", "go.sig"); err != nil {
		t.Fatal("ssh-keygen refuses goSign's signature")
	}
	if err := run(append(bytes.Clone(msg), 'x'), "-Y", "verify", "-f", "go_signers", "-I", Principal, "-n", Namespace, "-s", "go.sig"); err == nil {
		t.Fatal("ssh-keygen accepts a changed message")
	}
}

func TestParseAllowedSigners(t *testing.T) {
	good := string(readFile(t, "testdata/allowed_signers"))
	f := strings.Fields(good)
	for _, c := range []struct {
		name, in string
		n        int
		ok       bool
	}{
		{"one", good, 1, true},
		{"comments and blanks", "# x\n\n" + good, 1, true},
		{"none", "# no keys\n", 0, true},
		{"twice", good + good, 0, false},
		{"other principal", strings.Replace(good, Principal+" ", "someone ", 1), 0, false},
		{"no namespace", strings.Join([]string{f[0], f[2], f[3]}, " ") + "\n", 0, false},
		{"other namespace", strings.Replace(good, `namespaces="`+Namespace+`"`, `namespaces="file"`, 1), 0, false},
		{"rsa", strings.Replace(good, "ssh-ed25519", "ssh-rsa", 1), 0, false},
		{"bad base64", strings.Replace(good, f[3], "!!!", 1), 0, false},
	} {
		keys, err := ParseAllowedSigners([]byte(c.in))
		if (err == nil) != c.ok || len(keys) != c.n {
			t.Errorf("%s: %d keys, %v", c.name, len(keys), err)
		}
	}
}

// The node trusts exactly the current release key and the spare. Until the maintainer has made them,
// allowed_signers has none and this fails, so no build that trusts nothing can be released.
func TestTrustedKeys(t *testing.T) {
	keys, err := Trusted()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != NumTrusted {
		t.Fatalf("allowed_signers has %d release keys, want %d (the current key and the spare)", len(keys), NumTrusted)
	}
}

// keyLines are a file's key lines (no comments, blanks or trailing comments), in order.
func keyLines(t *testing.T, b []byte) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) < 4 {
			t.Fatalf("not a key line: %q", l)
		}
		out = append(out, strings.Join(f[:4], " "))
	}
	return out
}

// embedded is the allowed_signers block a shell script carries between its two marker lines.
func embedded(t *testing.T, path string) []byte {
	t.Helper()
	s := string(readFile(t, path))
	const begin, end = "# ---- release keys (node/manifest/allowed_signers) ----\n", "# ---- end of release keys ----\n"
	i, j := strings.Index(s, begin), strings.Index(s, end)
	if i < 0 || j < i {
		t.Fatalf("%s: no release keys block", path)
	}
	return []byte(s[i+len(begin) : j])
}

// Every copy of the release keys is the same list.
func TestKeyCopiesAgree(t *testing.T) {
	want := keyLines(t, allowedSigners)
	for _, path := range []string{"../packaging/linux/install.sh"} {
		if got := keyLines(t, embedded(t, path)); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s has release keys %q, node/manifest/allowed_signers has %q", path, got, want)
		}
	}
}
