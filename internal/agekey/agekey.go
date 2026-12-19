package agekey

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	hrp            = "age"
	pqHRP          = "age1pq"
	keySize        = 32
	mlkemKeySize   = 1184
	pqKeySize      = mlkemKeySize + keySize
	sshEd25519     = "ssh-ed25519"
	bech32Charset  = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	bech32Sep      = '1'
	checksumLen    = 6
	wordBits       = 5
	byteBits       = 8
	sshLengthBytes = 4
	notBech32      = 0xff
)

var (
	keySizes        = map[string]int{hrp: keySize, pqHRP: pqKeySize}
	fieldPrime      = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	bech32Generator = [...]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	bech32Values    = func() [256]byte {
		var values [256]byte
		for i := range values {
			values[i] = notBech32
		}
		for i := range byte(len(bech32Charset)) {
			values[bech32Charset[i]] = i
		}
		return values
	}()
)

type Recipient string

func ParseRecipient(s string) (Recipient, error) {
	if strings.HasPrefix(s, sshEd25519+" ") {
		blob, _, err := sshEd25519Blob(s)
		if err != nil {
			return "", fmt.Errorf("parsing ssh recipient %q: %w", s, err)
		}
		return Recipient(sshEd25519 + " " + base64.StdEncoding.EncodeToString(blob)), nil
	}
	gotHRP, data, err := bech32Decode(s)
	if err != nil {
		return "", fmt.Errorf("parsing age recipient %q: %w", s, err)
	}
	want, ok := keySizes[gotHRP]
	if !ok {
		return "", fmt.Errorf("parsing age recipient %q: prefix %q, want %q or %q", s, gotHRP, hrp, pqHRP)
	}
	key, err := convertBits(data, wordBits, byteBits, false)
	if err != nil {
		return "", fmt.Errorf("parsing age recipient %q: %w", s, err)
	}
	if len(key) != want {
		return "", fmt.Errorf("parsing age recipient %q: %d-byte key, want %d", s, len(key), want)
	}
	return Recipient(strings.ToLower(s)), nil
}

func FromSSHPublicKey(authorizedKey []byte) (Recipient, error) {
	_, point, err := sshEd25519Blob(string(authorizedKey))
	if err != nil {
		return "", err
	}
	u, err := edwardsToMontgomery(point)
	if err != nil {
		return "", err
	}
	data, err := convertBits(u, byteBits, wordBits, true)
	if err != nil {
		return "", err
	}
	return Recipient(bech32Encode(hrp, data)), nil
}

func sshEd25519Blob(authorizedKey string) (blob, point []byte, err error) {
	fields := strings.Fields(authorizedKey)
	if len(fields) < 2 || fields[0] != sshEd25519 {
		return nil, nil, fmt.Errorf("not an %s public key", sshEd25519)
	}
	blob, err = base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return nil, nil, fmt.Errorf("decoding the %s key: %w", sshEd25519, err)
	}
	keyType, rest, err := sshString(blob)
	if err != nil || string(keyType) != sshEd25519 {
		return nil, nil, fmt.Errorf("decoding the %s key: malformed key blob", sshEd25519)
	}
	point, rest, err = sshString(rest)
	if err != nil || len(point) != keySize || len(rest) != 0 {
		return nil, nil, fmt.Errorf("decoding the %s key: malformed key blob", sshEd25519)
	}
	return blob, point, nil
}

func sshString(b []byte) (value, rest []byte, err error) {
	if len(b) < sshLengthBytes {
		return nil, nil, errors.New("truncated")
	}
	n, rest := int64(binary.BigEndian.Uint32(b)), b[sshLengthBytes:]
	if n > int64(len(rest)) {
		return nil, nil, errors.New("truncated")
	}
	return rest[:n], rest[n:], nil
}

func edwardsToMontgomery(point []byte) ([]byte, error) {
	le := bytes.Clone(point)
	le[keySize-1] &= 0x7f
	y := new(big.Int).SetBytes(reverse(le))
	if y.Cmp(fieldPrime) >= 0 {
		return nil, errors.New("ed25519 key is not a canonical point encoding")
	}
	one := big.NewInt(1)
	denominator := new(big.Int).Mod(new(big.Int).Sub(one, y), fieldPrime)
	if denominator.Sign() == 0 {
		return nil, errors.New("ed25519 key has no X25519 equivalent")
	}
	u := new(big.Int).Add(one, y)
	u.Mul(u, new(big.Int).ModInverse(denominator, fieldPrime))
	u.Mod(u, fieldPrime)
	return reverse(u.FillBytes(make([]byte, keySize))), nil
}

func reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i, v := range b {
		out[len(b)-1-i] = v
	}
	return out
}

func polymodStep(chk uint32, v byte) uint32 {
	top := chk >> 25
	chk = (chk&0x1ffffff)<<wordBits ^ uint32(v)
	for i, g := range bech32Generator {
		if (top>>i)&1 == 1 {
			chk ^= g
		}
	}
	return chk
}

func polymod(h string, data []byte, trailingZeros int) uint32 {
	chk := uint32(1)
	for i := range len(h) {
		chk = polymodStep(chk, h[i]>>wordBits)
	}
	chk = polymodStep(chk, 0)
	for i := range len(h) {
		chk = polymodStep(chk, h[i]&31)
	}
	for _, v := range data {
		chk = polymodStep(chk, v)
	}
	for range trailingZeros {
		chk = polymodStep(chk, 0)
	}
	return chk
}

func bech32Encode(h string, data []byte) string {
	mod := polymod(h, data, checksumLen) ^ 1
	var b strings.Builder
	b.Grow(len(h) + 1 + len(data) + checksumLen)
	b.WriteString(h)
	b.WriteByte(bech32Sep)
	for _, d := range data {
		b.WriteByte(bech32Charset[d])
	}
	for i := range checksumLen {
		b.WriteByte(bech32Charset[(mod>>(wordBits*(checksumLen-1-i)))&31])
	}
	return b.String()
}

func bech32Decode(s string) (string, []byte, error) {
	if strings.ToLower(s) != s && strings.ToUpper(s) != s {
		return "", nil, errors.New("mixed case")
	}
	s = strings.ToLower(s)
	sep := strings.LastIndexByte(s, bech32Sep)
	if sep < 1 || sep+checksumLen+1 > len(s) {
		return "", nil, errors.New("not bech32: missing separator or checksum")
	}
	h := s[:sep]
	data := make([]byte, len(s)-sep-1)
	for i := range data {
		c := s[sep+1+i]
		if data[i] = bech32Values[c]; data[i] == notBech32 {
			return "", nil, fmt.Errorf("not bech32: invalid character %q", c)
		}
	}
	if polymod(h, data, 0) != 1 {
		return "", nil, errors.New("bad checksum")
	}
	return h, data[:len(data)-checksumLen], nil
}

func convertBits(data []byte, from, to uint, pad bool) ([]byte, error) {
	var acc uint32
	var bits uint
	maxValue := uint32(1)<<to - 1
	out := make([]byte, 0, len(data)*int(from)/int(to)+1)
	for _, v := range data {
		if uint32(v)>>from != 0 {
			return nil, fmt.Errorf("invalid %d-bit value %d", from, v)
		}
		acc = acc<<from | uint32(v)
		bits += from
		for bits >= to {
			bits -= to
			out = append(out, byte(acc>>bits&maxValue)) //nolint:gosec
		}
	}
	if pad {
		if bits > 0 {
			out = append(out, byte(acc<<(to-bits)&maxValue)) //nolint:gosec
		}
		return out, nil
	}
	if bits >= from || acc<<(to-bits)&maxValue != 0 {
		return nil, errors.New("invalid padding")
	}
	return out, nil
}
