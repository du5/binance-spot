package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"
)

func TestGenerateKeyFiles(t *testing.T) {
	dir := t.TempDir()

	privatePath, publicPath, publicPEM, err := generateKeyFiles(dir, false)
	if err != nil {
		t.Fatalf("generateKeyFiles: %v", err)
	}

	privateData, err := os.ReadFile(privatePath)
	if err != nil {
		t.Fatalf("read private key: %v", err)
	}
	publicData, err := os.ReadFile(publicPath)
	if err != nil {
		t.Fatalf("read public key: %v", err)
	}
	if !bytes.Equal(publicData, publicPEM) {
		t.Fatal("returned public key does not match file content")
	}

	privateBlock, _ := pem.Decode(privateData)
	if privateBlock == nil || privateBlock.Type != "PRIVATE KEY" {
		t.Fatalf("private key PEM block = %#v, want PRIVATE KEY", privateBlock)
	}
	privateAny, err := x509.ParsePKCS8PrivateKey(privateBlock.Bytes)
	if err != nil {
		t.Fatalf("parse private key: %v", err)
	}
	privateKey, ok := privateAny.(ed25519.PrivateKey)
	if !ok {
		t.Fatalf("private key type = %T, want ed25519.PrivateKey", privateAny)
	}

	publicBlock, _ := pem.Decode(publicData)
	if publicBlock == nil || publicBlock.Type != "PUBLIC KEY" {
		t.Fatalf("public key PEM block = %#v, want PUBLIC KEY", publicBlock)
	}
	publicAny, err := x509.ParsePKIXPublicKey(publicBlock.Bytes)
	if err != nil {
		t.Fatalf("parse public key: %v", err)
	}
	publicKey, ok := publicAny.(ed25519.PublicKey)
	if !ok {
		t.Fatalf("public key type = %T, want ed25519.PublicKey", publicAny)
	}
	if !bytes.Equal(privateKey.Public().(ed25519.PublicKey), publicKey) {
		t.Fatal("public key does not match private key")
	}

	message := []byte("ping")
	signature := ed25519.Sign(privateKey, message)
	if !ed25519.Verify(publicKey, message, signature) {
		t.Fatal("signature verification failed")
	}

	info, err := os.Stat(privatePath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("private key permissions = %o, want 600", info.Mode().Perm())
	}

	if _, _, _, err := generateKeyFiles(dir, false); err == nil {
		t.Fatal("generateKeyFiles should refuse to overwrite existing keys")
	}
	if _, _, _, err := generateKeyFiles(dir, true); err != nil {
		t.Fatalf("generateKeyFiles with force: %v", err)
	}
}
