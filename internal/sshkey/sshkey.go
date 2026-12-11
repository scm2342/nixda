// Package sshkey makes the SSH host key of a worker (plans/04 §4): an ed25519 key in the OpenSSH format, without a
// dependency outside the standard library.
package sshkey

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
)

// Pair is a new key: the private key in the OpenSSH format, and the public key in the authorized_keys format.
type Pair struct {
	Private []byte // -----BEGIN OPENSSH PRIVATE KEY----- …
	Public  string // ssh-ed25519 AAAA… comment
}

func putString(b *bytes.Buffer, s []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	b.Write(n[:])
	b.Write(s)
}

func publicBlob(pub ed25519.PublicKey) []byte {
	var b bytes.Buffer
	putString(&b, []byte("ssh-ed25519"))
	putString(&b, pub)
	return b.Bytes()
}

// Ed25519 makes a new key pair.
func Ed25519(comment string) (Pair, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Pair{}, err
	}
	return encode(pub, priv, comment)
}

func encode(pub ed25519.PublicKey, priv ed25519.PrivateKey, comment string) (Pair, error) {
	var check [4]byte
	if _, err := rand.Read(check[:]); err != nil {
		return Pair{}, err
	}
	// The private section (PROTOCOL.key of OpenSSH): two equal check numbers, the key, the comment, the padding.
	var sec bytes.Buffer
	sec.Write(check[:])
	sec.Write(check[:])
	putString(&sec, []byte("ssh-ed25519"))
	putString(&sec, pub)
	putString(&sec, priv) // 64 bytes: the seed and the public key
	putString(&sec, []byte(comment))
	for i := byte(1); sec.Len()%8 != 0; i++ {
		sec.WriteByte(i)
	}
	var b bytes.Buffer
	b.WriteString("openssh-key-v1\x00")
	putString(&b, []byte("none")) // cipher
	putString(&b, []byte("none")) // KDF
	putString(&b, nil)            // KDF options
	var one [4]byte
	binary.BigEndian.PutUint32(one[:], 1)
	b.Write(one[:])
	putString(&b, publicBlob(pub))
	putString(&b, sec.Bytes())
	p := pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: b.Bytes()})
	public := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(publicBlob(pub))
	if comment != "" {
		public += " " + comment
	}
	return Pair{Private: p, Public: public}, nil
}

// PublicOf returns the public key (authorized_keys format, without a comment) of a private key of Ed25519.
func PublicOf(private []byte) (string, error) {
	blk, _ := pem.Decode(private)
	if blk == nil || blk.Type != "OPENSSH PRIVATE KEY" {
		return "", fmt.Errorf("not an OpenSSH private key")
	}
	r := bytes.NewReader(blk.Bytes)
	magic := make([]byte, len("openssh-key-v1\x00"))
	if _, err := r.Read(magic); err != nil || string(magic) != "openssh-key-v1\x00" {
		return "", fmt.Errorf("not an OpenSSH private key")
	}
	get := func() ([]byte, error) {
		var n uint32
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			return nil, err
		}
		if int(n) > r.Len() {
			return nil, fmt.Errorf("truncated key")
		}
		s := make([]byte, n)
		_, err := r.Read(s)
		return s, err
	}
	for range 3 { // cipher, KDF, KDF options
		if _, err := get(); err != nil {
			return "", err
		}
	}
	var keys uint32
	if err := binary.Read(r, binary.BigEndian, &keys); err != nil || keys != 1 {
		return "", fmt.Errorf("expected one key")
	}
	blob, err := get()
	if err != nil {
		return "", err
	}
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob), nil
}
