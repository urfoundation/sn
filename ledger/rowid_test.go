package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// Fixed vectors, computed apart from this code (Python's hashlib over the same
// concatenation), so the server, the validator and snclaim agree byte for byte.
func TestRowIDVectors(t *testing.T) {
	saltCounting := [32]byte{}
	for i := range saltCounting {
		saltCounting[i] = byte(i)
	}
	idCounting := [16]byte{}
	for i := range idCounting {
		idCounting[i] = byte(i + 1)
	}
	idHigh := [16]byte{}
	for i := range idHigh {
		idHigh[i] = byte(i + 16)
	}
	saltFf, idAb := [32]byte{}, [16]byte{}
	for i := range saltFf {
		saltFf[i] = 0xff
	}
	for i := range idAb {
		idAb[i] = 0xab
	}
	for _, c := range []struct {
		domain string
		epoch  uint64
		salt   [32]byte
		id     [16]byte
		want   string
	}{
		{RowIDDomainProvider, 15, [32]byte{}, [16]byte{15: 1}, "d5c0024fae40a3b714c83e93cdf4ab85cccb7679ecf4946575e811199c793942"},
		{RowIDDomainProvider, 16, [32]byte{}, [16]byte{15: 1}, "0fe12b2d90f81f54479b454b05098931e5007f99ca8e373dac607bbd9ed7614d"},
		{RowIDDomainCensusClient, 15, saltCounting, idCounting, "5fded48889d9e001202b20334fcebb4676f4bf4166bdd4b71d290a369cefe76b"},
		{RowIDDomainCensusExtender, 1 << 40, saltFf, idAb, "658d7d00f439800ddf9346950f6491374c002719bb9899cee965ca9388a174bd"},
		{RowIDDomainCtfMember, 0, sha256.Sum256([]byte("salt")), idHigh, "f33ea3ce931d7d5b09869b786747b5c9c269d0b0a89e5968d48409a98b907310"},
	} {
		got := RowID(c.domain, c.epoch, c.salt, c.id)
		if hex.EncodeToString(got[:]) != c.want {
			t.Errorf("%s epoch %d: %x, want %s", c.domain, c.epoch, got, c.want)
		}
		// A row carries the first half.
		short := ShortRowID(c.domain, c.epoch, c.salt, c.id)
		if hex.EncodeToString(short[:]) != c.want[:32] {
			t.Errorf("%s epoch %d: short %x, want %s", c.domain, c.epoch, short, c.want[:32])
		}
	}
}

// Another domain, epoch, salt or id gives another row id, and no domain is a
// prefix of another, so no input reads as another domain's.
func TestRowIDSeparates(t *testing.T) {
	salt, otherSalt := [32]byte{1}, [32]byte{2}
	id, otherId := [16]byte{9}, [16]byte{10}
	base := RowID(RowIDDomainProvider, 15, salt, id)
	seen := map[[32]byte]string{base: "base"}
	for name, rowId := range map[string][32]byte{
		"epoch": RowID(RowIDDomainProvider, 16, salt, id),
		"salt":  RowID(RowIDDomainProvider, 15, otherSalt, id),
		"id":    RowID(RowIDDomainProvider, 15, salt, otherId),
	} {
		if previous, ok := seen[rowId]; ok {
			t.Fatalf("%s gives %s's row id", name, previous)
		}
		seen[rowId] = name
	}
	for _, domain := range RowIDDomains[1:] {
		rowId := RowID(domain, 15, salt, id)
		if previous, ok := seen[rowId]; ok {
			t.Fatalf("%s gives %s's row id", domain, previous)
		}
		seen[rowId] = domain
	}
	if RowID(RowIDDomainProvider, 15, salt, id) != base {
		t.Fatal("a row id is not a function of its inputs")
	}
	for i, a := range RowIDDomains {
		for j, b := range RowIDDomains {
			if i != j && strings.HasPrefix(b, a) {
				t.Fatalf("%q is a prefix of %q", a, b)
			}
		}
	}
}
