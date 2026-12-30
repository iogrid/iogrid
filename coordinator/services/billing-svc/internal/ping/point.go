package ping

import (
	"encoding/hex"
	"math/big"
	"slices"
)

// The curve of Ed25519 (RFC 8032, 5.1) is -x² + y² = 1 + dx²y², with whole numbers modulo p.
var (
	curve1 = big.NewInt(1)
	curveP = new(big.Int).Sub(new(big.Int).Lsh(curve1, 255), big.NewInt(19))
	curveD = new(big.Int).Mul(big.NewInt(-121665), new(big.Int).ModInverse(big.NewInt(121666), curveP))
)

// anybodys has the y of the eight points of small order as a key holds it, without the sign of x:
// 1, -1, then 0 and two more, each of which is the y of two points.
var anybodys = []string{
	"0100000000000000000000000000000000000000000000000000000000000000",
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"0000000000000000000000000000000000000000000000000000000000000000",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
}

// ownable reports whether 32 bytes can be the public key of somebody. For a point of small order
// everybody can sign, and the check of the standard library takes that. For bytes that are no
// point of the curve, or not the way in which RFC 8032 writes one, nobody has a private key.
func ownable(key []byte) bool {
	raw := slices.Clone(key)
	raw[len(raw)-1] &= 0x7f // the highest bit is the sign of x
	if slices.Contains(anybodys, hex.EncodeToString(raw)) {
		return false
	}
	slices.Reverse(raw)
	y := new(big.Int).SetBytes(raw)
	// x² = (y² - 1) / (dy² + 1) has a root when the product of the two has one.
	yy := new(big.Int).Mul(y, y)
	above := new(big.Int).Sub(yy, curve1)
	below := new(big.Int).Add(new(big.Int).Mul(curveD, yy), curve1)
	return y.Cmp(curveP) < 0 && big.Jacobi(above.Mul(above, below), curveP) == 1
}
