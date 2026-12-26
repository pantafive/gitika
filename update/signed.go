package update

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

// signed is a source of releases that takes the checksum of a download only from a signed statement. The module checks
// signatures too, but against a single key, and without the version: an old release could pass for a new one.
//
// The statement is the asset's name with ".sig" added. Its first line is what sha256sum prints, "<checksum>  <name>",
// and the name holds the version; the second line is the ECDSA signature of the first, newline included, in Base64.
type signed struct {
	updater.Provider
	statements updater.Provider
	keys       []*ecdsa.PublicKey
}

func newSigned(source github.Config, assetRe *regexp.Regexp, encoded []byte) (*signed, error) {
	var keys []*ecdsa.PublicKey
	for block, rest := pem.Decode(encoded); block != nil; block, rest = pem.Decode(rest) {
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("public key of the releases: %w", err)
		}
		key, ok := parsed.(*ecdsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("public key of the releases is a %T", parsed)
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("no public key of the releases")
	}
	assets, err := github.New(source)
	if err != nil {
		return nil, err
	}
	source.AssetMatcher = matching(regexp.MustCompile(strings.TrimSuffix(assetRe.String(), "$") + `\.sig$`))
	statements, err := github.New(source)
	if err != nil {
		return nil, err
	}
	return &signed{Provider: assets, statements: statements, keys: keys}, nil
}

func (s *signed) Check(ctx context.Context, request updater.CheckRequest) (*updater.Release, error) {
	release, err := s.Provider.Check(ctx, request)
	if err != nil || release == nil {
		return nil, err
	}
	found, err := s.statements.Check(ctx, request)
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, errors.New("the release changed while it was read")
	}
	var statement bytes.Buffer
	if err := s.statements.Download(ctx, found, &statement, func(int64, int64) {}); err != nil {
		return nil, err
	}
	digest, err := s.digest(statement.Bytes(), release.Artifact.Filename)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRefused, release.Artifact.Filename, err)
	}
	release.Verification = &updater.Verification{DigestAlgo: "sha256", Digest: digest}
	return release, nil
}

// digest is the checksum a signed statement gives for the file.
func (s *signed) digest(statement []byte, name string) ([]byte, error) {
	line, encoded, _ := bytes.Cut(statement, []byte("\n"))
	signature, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(encoded)))
	if err != nil {
		return nil, fmt.Errorf("signature: %w", err)
	}
	hash := sha256.Sum256(append(bytes.Clone(line), '\n'))
	if !slices.ContainsFunc(s.keys, func(key *ecdsa.PublicKey) bool { return ecdsa.VerifyASN1(key, hash[:], signature) }) {
		return nil, errors.New("not signed with a key of the releases")
	}
	checksum, named, _ := strings.Cut(string(line), "  ")
	digest, err := hex.DecodeString(checksum)
	if err != nil || len(digest) != sha256.Size || named != name {
		return nil, fmt.Errorf("the signature is for %q", line)
	}
	return digest, nil
}
