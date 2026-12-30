package matter

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"fmt"
	"math/big"
	"time"
)

// Fabric is what makes the devices of a place belong to this app: the key that signs their certificates, and who they are.
// Each app that a device is shared with has one of its own. Whoever has it can switch the devices, so it is kept like a
// password.
type Fabric struct {
	ID    uint64 `json:"id,string"`
	Root  []byte `json:"root"`  // the private key that signs
	Key   []byte `json:"key"`   // the private key of this app itself
	Epoch []byte `json:"epoch"` // the key all of them share
	Nodes []Node `json:"nodes"`
}

// Node is a device that was added.
type Node struct {
	ID    uint64 `json:"id,string"`
	Key   []byte `json:"key"`   // the public one
	Index uint8  `json:"index"` // its own number for this fabric
	Name  string `json:"name"`  // what to call it until it answers
}

const thisApp = 1 // the name of this app in each fabric

func NewFabric() (f Fabric, err error) {
	keys := [2][]byte{}
	for i := range keys {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return f, err
		}
		if keys[i], err = key.Bytes(); err != nil {
			return f, err
		}
	}
	return Fabric{ID: binary.BigEndian.Uint64(random(8))>>1 | 1, Root: keys[0], Key: keys[1], Epoch: random(16), Nodes: []Node{}}, nil
}

// identity is what follows from a fabric, ready to use.
type identity struct {
	fabric, node uint64
	short        uint64 // the fabric's name in the network
	signer, key  *ecdsa.PrivateKey
	root         []byte // the public key
	rootCert     []byte
	certificate  []byte // of this app
	epoch, group []byte
}

func (f Fabric) identity() (*identity, error) {
	h := &identity{fabric: f.ID, node: thisApp, epoch: f.Epoch}
	var err error
	if h.signer, err = ecdsa.ParseRawPrivateKey(elliptic.P256(), f.Root); err != nil {
		return nil, err
	}
	if h.key, err = ecdsa.ParseRawPrivateKey(elliptic.P256(), f.Key); err != nil {
		return nil, err
	}
	if h.root, err = h.signer.PublicKey.Bytes(); err != nil {
		return nil, err
	}
	short := derive(h.root[1:], binary.BigEndian.AppendUint64(nil, f.ID), "CompressedFabric", 8)
	h.short, h.group = binary.BigEndian.Uint64(short), derive(f.Epoch, short, "GroupKey v1.0", 16)
	if h.rootCert, err = h.issue(0, &h.signer.PublicKey); err != nil {
		return nil, err
	}
	h.certificate, err = h.issue(h.node, &h.key.PublicKey)
	return h, err
}

func name(number uint64) string { return fmt.Sprintf("%016X", number) }

var (
	matterName = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 37244, 1}
	epoch2000  = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	validFrom  = time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC) // a device without a clock starts its own there or later
	forever    = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
)

const rootName = 1

// issue makes the certificate of a device, or with node 0 the fabric's own. The signature is over the usual X.509 form, and
// what is sent is Matter's shorter one, from which the device builds the same X.509 form again.
func (h *identity) issue(node uint64, key *ecdsa.PublicKey) ([]byte, error) {
	public, err := key.Bytes()
	if err != nil {
		return nil, err
	}
	serial := random(16)
	serial[0] = serial[0]&0x3f | 0x40 // above zero, and never one byte shorter
	named := func(kind int, number uint64) pkix.AttributeTypeAndValue {
		return pkix.AttributeTypeAndValue{Type: append(matterName[:len(matterName):len(matterName)], kind), Value: asn1.RawValue{Tag: asn1.TagUTF8String, Bytes: []byte(name(number))}}
	}
	root := pkix.Name{ExtraNames: []pkix.AttributeTypeAndValue{named(4, rootName), named(5, h.fabric)}}
	rootTLV := list{{20, uint64(rootName)}, {21, h.fabric}}
	ownID, rootID := sha1.Sum(public), sha1.Sum(h.root)

	var problem error
	part := func(id int, critical bool, v any) pkix.Extension {
		raw, err := asn1.Marshal(v)
		if err != nil {
			problem = err
		}
		return pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, id}, Critical: critical, Value: raw}
	}
	type constraints struct {
		CA bool `asn1:"optional"`
	}
	type authority struct {
		ID []byte `asn1:"tag:0"`
	}
	subject, subjectTLV := root, rootTLV
	usage, usageTLV := asn1.BitString{Bytes: []byte{0x06}, BitLength: 7}, uint64(0x60) // signs certificates
	parts := []pkix.Extension{part(19, true, constraints{node == 0})}
	partsTLV := list{{1, structure{{1, node == 0}}}}
	if node != 0 {
		subject = pkix.Name{ExtraNames: []pkix.AttributeTypeAndValue{named(1, node), named(5, h.fabric)}}
		subjectTLV = list{{17, node}, {21, h.fabric}}
		usage, usageTLV = asn1.BitString{Bytes: []byte{0x80}, BitLength: 1}, 1 // signs messages
	}
	parts, partsTLV = append(parts, part(15, true, usage)), append(partsTLV, field{2, usageTLV})
	if node != 0 {
		both := []asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 2}, {1, 3, 6, 1, 5, 5, 7, 3, 1}} // as client and as server
		parts, partsTLV = append(parts, part(37, true, both)), append(partsTLV, field{3, array{uint64(2), uint64(1)}})
	}
	parts = append(parts, part(14, false, ownID[:]), part(35, false, authority{rootID[:]}))
	partsTLV = append(partsTLV, field{4, ownID[:]}, field{5, rootID[:]})
	if problem != nil {
		return nil, problem
	}

	der, err := x509.CreateCertificate(rand.Reader,
		&x509.Certificate{SerialNumber: new(big.Int).SetBytes(serial), Subject: subject, NotBefore: validFrom, NotAfter: forever, SignatureAlgorithm: x509.ECDSAWithSHA256, ExtraExtensions: parts},
		&x509.Certificate{Subject: root, PublicKey: &h.signer.PublicKey}, key, h.signer)
	if err != nil {
		return nil, err
	}
	made, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	var signature struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(made.Signature, &signature); err != nil {
		return nil, err
	}
	short := make([]byte, 64)
	signature.R.FillBytes(short[:32])
	signature.S.FillBytes(short[32:])
	return encode(structure{{1, serial}, {2, uint64(1)}, {3, rootTLV}, {4, uint64(validFrom.Sub(epoch2000) / time.Second)}, {5, uint64(0)}, {6, subjectTLV},
		{7, uint64(1)}, {8, uint64(1)}, {9, public}, {10, partsTLV}, {11, short}}), nil
}
