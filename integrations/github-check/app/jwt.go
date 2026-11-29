// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"time"
)

const (
	minKeyBits = 2048
	// jwtBackdate absorbs clock drift, as GitHub recommends.
	jwtBackdate = 60 * time.Second
	// jwtLifetime stays under GitHub's 10-minute cap on exp, with a minute
	// to spare for drift the other way.
	jwtLifetime = 9 * time.Minute
)

// ParsePrivateKey reads the App's RSA private key from PEM. It takes PKCS #1,
// which GitHub's download uses, and PKCS #8, and refuses a key under 2048
// bits. Errors never include the key.
func ParsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("private key is not PEM")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("private key is not a valid PKCS #1 RSA key")
		}
		key = k
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("private key is not a valid PKCS #8 key")
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("private key is not an RSA key")
		}
		key = rk
	default:
		return nil, fmt.Errorf("private key PEM block is %q, not an RSA private key", block.Type)
	}
	if key.N.BitLen() < minKeyBits {
		return nil, fmt.Errorf("private key has %d bits, under %d", key.N.BitLen(), minKeyBits)
	}
	return key, nil
}

// appJWT returns the RS256 JWT that authenticates as the App itself. It is
// good only for asking for an installation token.
func appJWT(appID int64, key *rsa.PrivateKey, now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	claims, err := json.Marshal(struct {
		IssuedAt  int64  `json:"iat"`
		ExpiresAt int64  `json:"exp"`
		Issuer    string `json:"iss"`
	}{
		IssuedAt:  now.Add(-jwtBackdate).Unix(),
		ExpiresAt: now.Add(jwtLifetime).Unix(),
		Issuer:    strconv.FormatInt(appID, 10),
	})
	if err != nil {
		return "", err
	}
	signed := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign app JWT: %w", err)
	}
	return signed + "." + enc.EncodeToString(sig), nil
}
