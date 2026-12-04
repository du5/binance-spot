package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

const (
	privateKeyFilename = "ed25519-private.pem"
	publicKeyFilename  = "ed25519-public.pem"
)

func main() {
	outDir := flag.String("out-dir", ".", "密钥输出目录")
	force := flag.Bool("force", false, "覆盖已存在的密钥文件")
	flag.Parse()

	privatePath, publicPath, publicPEM, err := generateKeyFiles(*outDir, *force)
	if err != nil {
		log.Fatalf("生成密钥失败: %v", err)
	}

	fmt.Printf("Ed25519 密钥已生成:\n\n")
	fmt.Printf("  私钥: %s (权限 0600, 请妥善保管, 不要提交到版本库)\n", privatePath)
	fmt.Printf("  公钥: %s\n\n", publicPath)
	fmt.Printf("公钥内容 (在币安创建 API Key 时粘贴):\n\n%s\n", publicPEM)
	fmt.Printf("下一步:\n")
	fmt.Printf("  1. 币安 API 管理 -> 创建 API Key -> 选择 Ed25519 -> 粘贴上面的公钥。\n")
	fmt.Printf("  2. 在 .env 中配置:\n")
	fmt.Printf("       API_KEY=<币安提供的 API Key>\n")
	fmt.Printf("       KEY_TYPE=ed25519\n")
	fmt.Printf("       SECRET_KEY_FILE=%s\n", privatePath)
	fmt.Printf("  3. 确认私钥文件已被 .gitignore 忽略。\n")
}

func generateKeyFiles(dir string, force bool) (privatePath, publicPath string, publicPEM []byte, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", nil, fmt.Errorf("创建目录 %s 失败: %w", dir, err)
	}

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", nil, fmt.Errorf("生成 Ed25519 密钥失败: %w", err)
	}

	privateDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return "", "", nil, fmt.Errorf("编码私钥失败: %w", err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return "", "", nil, fmt.Errorf("编码公钥失败: %w", err)
	}

	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})
	publicPEM = pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER})

	privatePath = filepath.Join(dir, privateKeyFilename)
	publicPath = filepath.Join(dir, publicKeyFilename)

	if err := writeKeyFile(privatePath, privatePEM, 0o600, force); err != nil {
		return "", "", nil, err
	}
	if err := writeKeyFile(publicPath, publicPEM, 0o644, force); err != nil {
		return "", "", nil, err
	}
	return privatePath, publicPath, publicPEM, nil
}

func writeKeyFile(path string, data []byte, perm os.FileMode, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE
	if force {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_EXCL
	}

	file, err := os.OpenFile(path, flags, perm)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s 已存在, 如需覆盖请加 -force", path)
		}
		return fmt.Errorf("创建 %s 失败: %w", path, err)
	}
	defer file.Close()

	if err := file.Chmod(perm); err != nil {
		return fmt.Errorf("设置 %s 权限失败: %w", path, err)
	}
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", path, err)
	}
	return nil
}
