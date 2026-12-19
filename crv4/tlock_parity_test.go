// The timelock in parity with a second BLS12-381 implementation. The package
// computes on gnark-crypto; the reference here is the tle scheme written again
// over kilic/bls12-381, with standard library hashes and cipher.
package crv4

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	bls12381 "github.com/consensys/gnark-crypto/ecc/bls12-381"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fp"
	kilic "github.com/kilic/bls12-381"
)

// Quicknet's own signature of round 1000, as golden_test.go has it. The tests
// open ciphertexts made for quicknet's pinned key with it, on both sides, which
// only the real signature can do.
var quicknetSigs = map[uint64]string{
	1000: quicknetRound1000SigHex,
}

// referenceScalar is h3: sha256 of sigma and esk as a big-endian integer,
// modulo the group order.
func referenceScalar(sigma, esk []byte) *big.Int {
	digest := sha256.Sum256(slices.Concat(sigma, esk))
	r := new(big.Int).SetBytes(digest[:])
	return r.Mod(r, kilic.NewG1().Q())
}

// referenceGt is the pairing of the points as arkworks serializes it: kilic
// writes the twelve coefficients big-endian from the highest down, so the
// reverse is every coefficient little-endian from the lowest up.
func referenceGt(g1 *kilic.PointG1, g2 *kilic.PointG2) []byte {
	out := kilic.NewGT().ToBytes(kilic.NewEngine().AddPair(g1, g2).Result())
	slices.Reverse(out)
	return out
}

func referenceIdentity(t *testing.T, round uint64) *kilic.PointG1 {
	t.Helper()
	message := sha256.Sum256(new(big.Int).SetUint64(round).FillBytes(make([]byte, 8)))
	point, err := kilic.NewG1().HashToCurve(message[:], []byte("BLS_SIG_BLS12381G1_XMD:SHA-256_SSWU_RO_NUL_"))
	if err != nil {
		t.Fatal(err)
	}
	return point
}

func referenceXor(a, b []byte) []byte {
	out := make([]byte, len(a))
	for i := range a {
		out[i] = a[i] ^ b[i]
	}
	return out
}

// referenceVec is arkworks' Vec<u8>: a little-endian u64 length and the bytes.
func referenceVec(b []byte) []byte {
	var out bytes.Buffer
	if err := errors.Join(binary.Write(&out, binary.LittleEndian, uint64(len(b))), binary.Write(&out, binary.LittleEndian, b)); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func referenceGcm(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

// referenceEncrypt is the tle ciphertext of payload for a round, under the
// beacon key and the entropy in the order EncryptWithRand draws it: esk, t,
// nonce. The pairing takes r on the G1 side, where the package takes it on the
// G2 side.
func referenceEncrypt(t *testing.T, beacon *kilic.PointG2, entropy, payload []byte, round uint64) []byte {
	t.Helper()
	esk, seed, nonce := entropy[:32], entropy[32:64], entropy[64:76]
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	sigmaHash := sha256.Sum256(seed)
	sigma := sigmaHash[:]
	r := referenceScalar(sigma, esk)
	u := g2.MulScalarBig(g2.New(), g2.One(), r)
	identity := g1.MulScalarBig(g1.New(), referenceIdentity(t, round), r)
	mask := sha256.Sum256(referenceGt(identity, beacon))
	sigmaMask := sha256.Sum256(sigma)
	body := slices.Concat(referenceVec(referenceGcm(esk).Seal(nil, nonce, payload, nil)), referenceVec(nonce))
	return slices.Concat(g2.ToCompressed(u), referenceVec(referenceXor(sigma, mask[:])), referenceVec(referenceXor(esk, sigmaMask[:])), referenceVec(body), referenceVec([]byte("AES_GCM_")))
}

// referenceParse splits a ciphertext into U, V, W, the sealed payload and the
// nonce, or reports why it is not one.
func referenceParse(ciphertext []byte) (u *kilic.PointG2, v, w, sealed, nonce []byte, err error) {
	take := func(from *[]byte, count uint64) []byte {
		if err != nil || count > uint64(len(*from)) {
			err = errors.Join(err, io.ErrUnexpectedEOF)
			return nil
		}
		out := (*from)[:count]
		*from = (*from)[count:]
		return out
	}
	vec := func(from *[]byte) []byte {
		var length uint64
		if head := take(from, 8); head != nil {
			err = errors.Join(err, binary.Read(bytes.NewReader(head), binary.LittleEndian, &length))
		}
		return take(from, length)
	}
	rest := ciphertext
	point := take(&rest, 96)
	v, w = vec(&rest), vec(&rest)
	body, suite := vec(&rest), vec(&rest)
	sealed, nonce = vec(&body), vec(&body)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if len(rest) != 0 || len(body) != 0 || len(v) != 32 || len(w) != 32 || string(suite) != "AES_GCM_" {
		return nil, nil, nil, nil, nil, errors.New("not a tle ciphertext")
	}
	u, err = kilic.NewG2().FromCompressed(point)
	return u, v, w, sealed, nonce, err
}

// referenceDecrypt opens a ciphertext with a round's signature.
func referenceDecrypt(ciphertext, signature []byte) ([]byte, error) {
	u, v, w, sealed, nonce, err := referenceParse(ciphertext)
	if err != nil {
		return nil, err
	}
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	key, err := g1.FromCompressed(signature)
	if err != nil {
		return nil, err
	}
	mask := sha256.Sum256(referenceGt(key, u))
	sigma := referenceXor(v, mask[:])
	sigmaMask := sha256.Sum256(sigma)
	esk := referenceXor(w, sigmaMask[:])
	if !g2.Equal(g2.MulScalarBig(g2.New(), g2.One(), referenceScalar(sigma, esk)), u) {
		return nil, errors.New("U is not r times the generator")
	}
	if len(nonce) != 12 {
		return nil, errors.New("nonce length")
	}
	return referenceGcm(esk).Open(nil, nonce, sealed, nil)
}

// withParityBeacon makes a generated key the beacon's for the test, and
// returns it with its signer: quicknet's own signatures exist only for the
// rounds drand has published.
func withParityBeacon(t *testing.T, random *rand.Rand) (*kilic.PointG2, func(uint64) []byte) {
	t.Helper()
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	secret := new(big.Int).SetBytes(parityBytes(random, 32))
	secret.Mod(secret, g1.Q())
	beacon := g2.MulScalarBig(g2.New(), g2.One(), secret)
	saved := quicknetPubKey
	t.Cleanup(func() { quicknetPubKey = saved })
	if _, err := quicknetPubKey.SetBytes(g2.ToCompressed(beacon)); err != nil {
		t.Fatal(err)
	}
	return beacon, func(round uint64) []byte {
		return g1.ToCompressed(g1.MulScalarBig(g1.New(), referenceIdentity(t, round), secret))
	}
}

var parityRounds = []uint64{0, 1, 255, 256, 1000, math.MaxUint32, math.MaxUint32 + 1, math.MaxInt64, math.MaxUint64}

// RFC 9380's vectors for BLS12381G1_XMD:SHA-256_SSWU_RO_ (J.9.1), as
// gnark-crypto's hash_vectors_test.go and blst's
// bindings/vectors/hash_to_curve carry them in the module cache, hold for the
// hash to G1 the timelock and the draw use, and for the reference's. Under
// quicknet's tag the two agree on rounds and on random messages.
func TestHashToG1MatchesRfc9380AndReference(t *testing.T) {
	tag := []byte("QUUX-V01-CS02-with-BLS12381G1_XMD:SHA-256_SSWU_RO_")
	hash := func(message, tag []byte) (string, string) {
		point, err := bls12381.HashToG1(message, tag)
		if err != nil {
			t.Fatal(err)
		}
		reference, err := kilic.NewG1().HashToCurve(message, tag)
		if err != nil {
			t.Fatal(err)
		}
		raw := point.RawBytes()
		return hex.EncodeToString(raw[:]), hex.EncodeToString(kilic.NewG1().ToUncompressed(reference))
	}
	for _, vector := range []struct{ message, x, y string }{
		{"", "052926add2207b76ca4fa57a8734416c8dc95e24501772c814278700eed6d1e4e8cf62d9c09db0fac349612b759e79a1", "08ba738453bfed09cb546dbb0783dbb3a5f1f566ed67bb6be0e8c67e2e81a4cc68ee29813bb7994998f3eae0c9c6a265"},
		{"abc", "03567bc5ef9c690c2ab2ecdf6a96ef1c139cc0b2f284dca0a9a7943388a49a3aee664ba5379a7655d3c68900be2f6903", "0b9c15f3fe6e5cf4211f346271d7b01c8f3b28be689c8429c85b67af215533311f0b8dfaaa154fa6b88176c229f2885d"},
		{"abcdef0123456789", "11e0b079dea29a68f0383ee94fed1b940995272407e3bb916bbf268c263ddd57a6a27200a784cbc248e84f357ce82d98", "03a87ae2caf14e8ee52e51fa2ed8eefe80f02457004ba4d486d6aa1f517c0889501dc7413753f9599b099ebcbbd2d709"},
		{"q128_" + strings.Repeat("q", 128), "15f68eaa693b95ccb85215dc65fa81038d69629f70aeee0d0f677cf22285e7bf58d7cb86eefe8f2e9bc3f8cb84fac488", "1807a1d50c29f430b8cafc4f8638dfeeadf51211e1602a5f184443076715f91bb90a48ba1e370edce6ae1062f5e6dd38"},
		{"a512_" + strings.Repeat("a", 512), "082aabae8b7dedb0e78aeb619ad3bfd9277a2f77ba7fad20ef6aabdc6c31d19ba5a6d12283553294c1825c4b3ca2dcfe", "05b84ae5a942248eea39e1d91030458c40153f3b654ab7872d779ad1e942856a20c438e8d99bc8abfbf74729ce1f7ac8"},
	} {
		point, reference := hash([]byte(vector.message), tag)
		if published := vector.x + vector.y; point != published || reference != published {
			t.Errorf("%.10q: %s, reference %s, RFC 9380 %s", vector.message, point, reference, published)
		}
	}
	random := parityRand(t)
	messages := [][]byte{}
	for _, round := range parityRounds {
		messages = append(messages, RoundIdentity(round))
	}
	for range 100 {
		messages = append(messages, parityBytes(random, random.IntN(200)))
	}
	for _, message := range messages {
		if point, reference := hash(message, []byte(QuicknetDST)); point != reference {
			t.Fatalf("message %x: %s, reference %s", message, point, reference)
		}
	}
	for _, round := range parityRounds {
		point, err := bls12381.HashToG1(RoundIdentity(round), []byte(QuicknetDST))
		if err != nil {
			t.Fatal(err)
		}
		if raw := point.Bytes(); !bytes.Equal(raw[:], kilic.NewG1().ToCompressed(referenceIdentity(t, round))) {
			t.Fatalf("identity of round %d: %x", round, raw)
		}
	}
}

// The first thousand multiples of both generators, infinity first, compress to
// the zcash vectors every BLS12-381 library tests against (by the sha256 of
// g1_compressed_valid_test_vectors.dat and g2's, as kilic/bls12-381 v0.1.0
// carries them in tests/) and decompress back.
func TestCompressedPointsMatchPublishedZcashVectors(t *testing.T) {
	_, _, g1, g2 := bls12381.Generators()
	g1Hash, g2Hash := sha256.New(), sha256.New()
	var p1 bls12381.G1Affine
	var p2 bls12381.G2Affine
	for i := range 1000 {
		b1, b2 := p1.Bytes(), p2.Bytes()
		g1Hash.Write(b1[:])
		g2Hash.Write(b2[:])
		var back1 bls12381.G1Affine
		var back2 bls12381.G2Affine
		_, err1 := back1.SetBytes(b1[:])
		_, err2 := back2.SetBytes(b2[:])
		if err1 != nil || err2 != nil || !back1.Equal(&p1) || !back2.Equal(&p2) {
			t.Fatalf("multiple %d does not decompress to itself: %v, %v", i, err1, err2)
		}
		p1.Add(&p1, &g1)
		p2.Add(&p2, &g2)
	}
	if digest := hex.EncodeToString(g1Hash.Sum(nil)); digest != "8acaa1d512b4cf96f4740e4c9afc19ba4618d48fe251c452a19382395bcd0929" {
		t.Errorf("G1 vectors hash to %s", digest)
	}
	if digest := hex.EncodeToString(g2Hash.Sum(nil)); digest != "b75bc2e41289adda41e448e56a1ea39b11009a27b02e8676c8b86defedc05deb" {
		t.Errorf("G2 vectors hash to %s", digest)
	}
}

// The target group element hashes over the same 576 bytes as the reference's
// for random points, for the generators and for the unit, which is the
// pairing with infinity.
func TestGtArkBytesMatchesReference(t *testing.T) {
	random := parityRand(t)
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	for i := range 40 {
		a, b := new(big.Int).SetBytes(parityBytes(random, 31)), new(big.Int).SetBytes(parityBytes(random, 31))
		switch i {
		case 0:
			a, b = big.NewInt(1), big.NewInt(1)
		case 1:
			a = big.NewInt(0)
		case 2:
			b = big.NewInt(0)
		}
		p, q := g1.MulScalarBig(g1.New(), g1.One(), a), g2.MulScalarBig(g2.New(), g2.One(), b)
		var pg bls12381.G1Affine
		var qg bls12381.G2Affine
		_, err1 := pg.SetBytes(g1.ToCompressed(p))
		_, err2 := qg.SetBytes(g2.ToCompressed(q))
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
		gt, err := bls12381.Pair([]bls12381.G1Affine{pg}, []bls12381.G2Affine{qg})
		if err != nil {
			t.Fatal(err)
		}
		encoded := gtArkBytes(&gt)
		if reference := referenceGt(p, q); !bytes.Equal(encoded, reference) {
			t.Fatalf("e(%d G1, %d G2):\n got  %x\n want %x", a, b, encoded, reference)
		}
		if unit := append([]byte{1}, make([]byte, 575)...); bytes.Equal(encoded, unit) != (i == 1 || i == 2) {
			t.Fatalf("e(%d G1, %d G2) is the unit: %t", a, b, i != 1 && i != 2)
		}
	}
}

// For the same entropy the package and the reference write the same bytes, for
// quicknet's key and a generated one, empty to oversized payloads and the
// smallest and largest rounds and entropy.
func TestEncryptMatchesReference(t *testing.T) {
	random := parityRand(t)
	raw, err := hex.DecodeString(QuicknetPublicKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	beacon, err := kilic.NewG2().FromCompressed(raw)
	if err != nil {
		t.Fatal(err)
	}
	check := func(entropy, payload []byte, round uint64) {
		t.Helper()
		ciphertext, err := EncryptWithRand(bytes.NewReader(entropy), payload, round)
		if err != nil {
			t.Fatal(err)
		}
		if reference := referenceEncrypt(t, beacon, entropy, payload, round); !bytes.Equal(ciphertext, reference) {
			t.Fatalf("round %d, entropy %x, payload %x:\n got  %x\n want %x", round, entropy, payload, ciphertext, reference)
		}
	}
	for range 2 {
		for _, length := range []int{0, 1, 15, 16, 17, 59, MaxCommitSizeBytes - 244, MaxCommitSizeBytes, 100_000} {
			check(parityBytes(random, 76), parityBytes(random, length), random.Uint64())
		}
		for _, round := range parityRounds {
			check(parityBytes(random, 76), parityBytes(random, 40), round)
		}
		check(make([]byte, 76), nil, 0)
		check(bytes.Repeat([]byte{0xff}, 76), []byte{0xff}, math.MaxUint64)
		for range 40 {
			check(parityBytes(random, 76), parityBytes(random, random.IntN(300)), random.Uint64()>>random.IntN(64))
		}
		beacon, _ = withParityBeacon(t, random)
	}
	for short := range 76 {
		if _, err := EncryptWithRand(bytes.NewReader(make([]byte, short)), nil, 1); err == nil {
			t.Fatalf("%d bytes of entropy were enough", short)
		}
	}
}

// Each side opens the other's ciphertexts: with quicknet's own signature of
// round 1000, and with a generated beacon's for random rounds.
func TestDecryptMatchesReferenceBothWays(t *testing.T) {
	random := parityRand(t)
	raw, err := hex.DecodeString(QuicknetPublicKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	beacon, err := kilic.NewG2().FromCompressed(raw)
	if err != nil {
		t.Fatal(err)
	}
	check := func(signature []byte, payload []byte, round uint64) {
		t.Helper()
		opened, err := Decrypt(referenceEncrypt(t, beacon, parityBytes(random, 76), payload, round), signature)
		if err != nil || !bytes.Equal(opened, payload) {
			t.Fatalf("round %d: the reference's ciphertext of %x opened as %x: %v", round, payload, opened, err)
		}
		ciphertext, err := Encrypt(payload, round)
		if err != nil {
			t.Fatal(err)
		}
		opened, err = referenceDecrypt(ciphertext, signature)
		if err != nil || !bytes.Equal(opened, payload) {
			t.Fatalf("round %d: the reference opened %x as %x: %v", round, ciphertext, opened, err)
		}
	}
	for round, signatureHex := range quicknetSigs {
		signature, err := hex.DecodeString(signatureHex)
		if err != nil {
			t.Fatal(err)
		}
		check(signature, parityBytes(random, 59), round)
	}
	var sign func(uint64) []byte
	beacon, sign = withParityBeacon(t, random)
	for _, round := range parityRounds {
		check(sign(round), parityBytes(random, random.IntN(200)), round)
	}
	for range 40 {
		round := random.Uint64() >> random.IntN(64)
		check(sign(round), parityBytes(random, random.IntN(200)), round)
	}
}

// A ciphertext changed in any byte, cut at any length or extended, and one
// opened with a changed signature, is refused by both sides.
func TestDecryptRefusesWhatReferenceRefuses(t *testing.T) {
	random := parityRand(t)
	beacon, sign := withParityBeacon(t, random)
	payload := parityBytes(random, 20)
	ciphertext, signature := referenceEncrypt(t, beacon, parityBytes(random, 76), payload, 7), sign(7)
	check := func(name string, ciphertext, signature []byte, accept bool) {
		t.Helper()
		opened, err := Decrypt(ciphertext, signature)
		reference, referenceErr := referenceDecrypt(ciphertext, signature)
		if (err == nil) != (referenceErr == nil) || (err == nil) != accept || !bytes.Equal(opened, reference) {
			t.Fatalf("%s: ciphertext %x, signature %x: opened %x, %v; reference %x, %v", name, ciphertext, signature, opened, err, reference, referenceErr)
		}
	}
	check("unchanged", ciphertext, signature, true)
	for i := range ciphertext {
		changed := bytes.Clone(ciphertext)
		changed[i] ^= 1 << random.IntN(8)
		check("changed ciphertext", changed, signature, false)
		check("cut ciphertext", ciphertext[:i], signature, false)
	}
	for i := range signature {
		changed := bytes.Clone(signature)
		changed[i] ^= 1 << random.IntN(8)
		check("changed signature", ciphertext, changed, false)
		check("cut signature", ciphertext, signature[:i], false)
	}
	check("extended ciphertext", append(bytes.Clone(ciphertext), 0), signature, false)
	check("another round's signature", ciphertext, sign(8), false)
	check("negated signature", ciphertext, append([]byte{signature[0] ^ 0x20}, signature[1:]...), false)
	check("infinity as signature", ciphertext, append([]byte{0xc0}, make([]byte, 47)...), false)
	infinity := append([]byte{0xc0}, make([]byte, 95)...)
	check("infinity as U", append(infinity, ciphertext[96:]...), signature, false)
	// U that is not r times the generator, with V made for it: the payload
	// still opens, and only the check of U refuses it
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	u, err := g2.FromCompressed(ciphertext[:96])
	if err != nil {
		t.Fatal(err)
	}
	key, err := g1.FromCompressed(signature)
	if err != nil {
		t.Fatal(err)
	}
	mask := sha256.Sum256(referenceGt(key, u))
	sigma := referenceXor(ciphertext[104:136], mask[:])
	otherU := g2.Double(g2.New(), u)
	otherMask := sha256.Sum256(referenceGt(key, otherU))
	check("U not r times the generator", slices.Concat(g2.ToCompressed(otherU), referenceVec(referenceXor(sigma, otherMask[:])), ciphertext[136:]), signature, false)
	// A length that overflows, and vectors cut or padded inside a whole frame.
	for _, length := range []uint64{0, 31, 33, math.MaxInt64, math.MaxUint64, math.MaxUint64 - 7} {
		changed := bytes.Clone(ciphertext)
		binary.LittleEndian.PutUint64(changed[96:], length)
		check("V length", changed, signature, false)
	}
	for _, length := range []int{0, 31, 33} {
		for _, field := range []string{"V", "W"} {
			v, w := ciphertext[104:136], ciphertext[144:176]
			resized := append(bytes.Clone(v), 0)[:length]
			if field == "V" {
				v = resized
			} else {
				w = resized
			}
			check(field+" size", slices.Concat(ciphertext[:96], referenceVec(v), referenceVec(w), ciphertext[176:]), signature, false)
		}
	}
	for _, nonce := range [][]byte{nil, make([]byte, 11), make([]byte, 13)} {
		body := slices.Concat(referenceVec(make([]byte, 36)), referenceVec(nonce))
		check("nonce size", slices.Concat(ciphertext[:176], referenceVec(body), referenceVec([]byte("AES_GCM_"))), signature, false)
	}
	check("another suite", append(bytes.Clone(ciphertext[:len(ciphertext)-1]), '-'), signature, false)
}

// decryptTakesOverlongSignature is what Decrypt does with a signature of more
// than 48 bytes: since fix/tlock-signature-length-1219 it refuses one, as
// kilic does. A change that makes it take one again sets this to true.
const decryptTakesOverlongSignature = false

// A difference reported on 2026-12-19 and fixed the same day: Decrypt read a
// signature from the front of its argument, so it took bytes after the 48 and
// the 96-byte uncompressed form, where kilic refuses both. Now it refuses them
// too; were it to take one again, the plaintext must still be the right one.
func TestDecryptOverlongSignatureRefusedAsReference(t *testing.T) {
	random := parityRand(t)
	beacon, sign := withParityBeacon(t, random)
	payload := parityBytes(random, 20)
	ciphertext, signature := referenceEncrypt(t, beacon, parityBytes(random, 76), payload, 7), sign(7)
	point, err := kilic.NewG1().FromCompressed(signature)
	if err != nil {
		t.Fatal(err)
	}
	for name, overlong := range map[string][]byte{
		"extended":     append(bytes.Clone(signature), 0),
		"doubled":      append(bytes.Clone(signature), signature...),
		"uncompressed": kilic.NewG1().ToUncompressed(point),
	} {
		if _, err := referenceDecrypt(ciphertext, overlong); err == nil {
			t.Errorf("%s: the reference took %x", name, overlong)
		}
		opened, err := Decrypt(ciphertext, overlong)
		if taken := err == nil; taken != decryptTakesOverlongSignature {
			t.Errorf("%s: %x taken %t, recorded %t: %v", name, overlong, taken, decryptTakesOverlongSignature, err)
		}
		if err == nil && !bytes.Equal(opened, payload) {
			t.Errorf("%s: %x opened another plaintext, %x", name, overlong, opened)
		}
	}
}

// parityG1 returns the compressed point of G1's curve at x, or false when x is
// on no point. y is found with math/big alone, so the point may lie outside
// the subgroup, which no library here would build.
func parityG1(x *big.Int) ([]byte, bool) {
	p := fp.Modulus()
	square := new(big.Int).Exp(x, big.NewInt(3), p)
	square.Add(square, big.NewInt(4)).Mod(square, p)
	y := new(big.Int).ModSqrt(square, p)
	if y == nil {
		return nil, false
	}
	out := x.FillBytes(make([]byte, 48))
	out[0] |= 0x80
	if y.Cmp(new(big.Int).Rsh(p, 1)) > 0 {
		out[0] |= 0x20
	}
	return out, true
}

// Both sides take and refuse the same encodings of the two points that come
// from outside, the signature and U: points outside the subgroup, x off the
// curve, coordinates at or over the field's order, and every set of flags.
func TestPointEncodingsRefusedAsReference(t *testing.T) {
	random := parityRand(t)
	g1, g2 := kilic.NewG1(), kilic.NewG2()
	beacon, sign := withParityBeacon(t, random)
	ciphertext := referenceEncrypt(t, beacon, parityBytes(random, 76), []byte("points"), 7)
	refused := map[string]int{}
	checkSignature := func(name string, encoded []byte) {
		t.Helper()
		_, referenceErr := g1.FromCompressed(encoded)
		_, err := Decrypt(ciphertext, encoded)
		if badPoint := err != nil && strings.Contains(err.Error(), "bad signature point"); badPoint != (referenceErr != nil) {
			t.Fatalf("G1 %s %x: %v, reference %v", name, encoded, err, referenceErr)
		}
		if referenceErr != nil {
			refused["G1 "+referenceErr.Error()]++
		}
	}
	checkU := func(name string, encoded []byte) {
		t.Helper()
		_, referenceErr := g2.FromCompressed(encoded)
		_, err := parseTLECiphertext(append(bytes.Clone(encoded), ciphertext[96:]...))
		if (err != nil) != (referenceErr != nil) {
			t.Fatalf("G2 %s %x: %v, reference %v", name, encoded, err, referenceErr)
		}
		if referenceErr != nil {
			refused["G2 "+referenceErr.Error()]++
		}
	}
	modulus := fp.Modulus()
	signature, u := sign(7), ciphertext[:96]
	for flags := range 8 {
		// The top three bits: compressed, infinity, the larger y.
		for _, body := range [][]byte{signature, make([]byte, 48)} {
			encoded := bytes.Clone(body)
			encoded[0] = encoded[0]&0x1f | byte(flags)<<5
			checkSignature("flags", encoded)
		}
		for _, body := range [][]byte{u, make([]byte, 96)} {
			encoded := bytes.Clone(body)
			encoded[0] = encoded[0]&0x1f | byte(flags)<<5
			checkU("flags", encoded)
		}
	}
	for i := range 48 {
		encoded := append([]byte{0xc0}, make([]byte, 47)...)
		encoded[i] |= 1
		checkSignature("infinity with a bit", encoded)
	}
	for i := range 96 {
		encoded := append([]byte{0xc0}, make([]byte, 95)...)
		encoded[i] |= 1
		checkU("infinity with a bit", encoded)
	}
	outside := 0
	for range 60 {
		x := new(big.Int).SetBytes(parityBytes(random, 48))
		x.Mod(x, modulus)
		if encoded, ok := parityG1(x); ok {
			outside++
			checkSignature("random x on the curve", encoded)
		}
		offCurve := x.FillBytes(make([]byte, 48))
		offCurve[0] |= 0x80
		checkSignature("random x", offCurve)
		encoded := bytes.Clone(u)
		new(big.Int).Mod(new(big.Int).SetBytes(parityBytes(random, 48)), modulus).FillBytes(encoded[:48])
		encoded[0] |= 0x80 | byte(random.IntN(2))<<5
		checkU("random x", encoded)
	}
	if outside == 0 {
		t.Fatal("no point of the curve was tried")
	}
	// The order itself, the largest 381 bits, and valid points whose
	// coordinate is written with the order added, which fits for small ones.
	limit := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 381), modulus)
	for _, x := range []*big.Int{modulus, new(big.Int).Add(modulus, big.NewInt(1)), new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 381), big.NewInt(1))} {
		encoded := x.FillBytes(make([]byte, 48))
		encoded[0] |= 0x80
		checkSignature("x over the order", encoded)
		checkU("x1 over the order", append(bytes.Clone(encoded), u[48:]...))
		low := bytes.Clone(u)
		x.FillBytes(low[48:])
		checkU("x0 over the order", low)
	}
	aliases := 0
	for k := int64(1); aliases < 6 && k < 400; k++ {
		point1 := g1.ToCompressed(g1.MulScalarBig(g1.New(), g1.One(), big.NewInt(k)))
		point2 := g2.ToCompressed(g2.MulScalarBig(g2.New(), g2.One(), big.NewInt(k)))
		for _, coordinate := range []struct {
			point  []byte
			offset int
			check  func(string, []byte)
		}{{point1, 0, checkSignature}, {point2, 0, checkU}, {point2, 48, checkU}} {
			encoded := bytes.Clone(coordinate.point)
			flags := encoded[0] & 0xe0
			encoded[0] &= 0x1f
			field := encoded[coordinate.offset : coordinate.offset+48]
			if x := new(big.Int).SetBytes(field); x.Cmp(limit) < 0 {
				x.Add(x, modulus).FillBytes(field)
				encoded[0] |= flags
				coordinate.check("alias of a valid point", encoded)
				aliases++
			}
		}
	}
	for _, reason := range []string{"G1 point is not on correct subgroup", "G2 point is not on correct subgroup", "G1 point is not on curve", "G2 point is not on curve"} {
		if refused[reason] == 0 {
			t.Errorf("no encoding was refused as %q: %v", reason, refused)
		}
	}
	if aliases < 6 {
		t.Errorf("%d aliases of valid points", aliases)
	}
}
