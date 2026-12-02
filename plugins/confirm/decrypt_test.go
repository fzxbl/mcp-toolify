package confirm

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"testing"
)

// testEncrypt 用飞书方案把明文加密成 base64(IV+AES-256-CBC(PKCS7))，供解密/回调测试构造密文。
// key 经 sha256 得 32 字节 AES key；IV 随机 16 字节置于密文前。与 feishuDecrypt 互逆。
func testEncrypt(t *testing.T, plaintext, key string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plaintext)%aes.BlockSize
	data := append([]byte(plaintext), make([]byte, pad)...)
	for i := len(plaintext); i < len(data); i++ {
		data[i] = byte(pad)
	}
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
	return base64.StdEncoding.EncodeToString(append(iv, data...))
}

func TestFeishuDecrypt(t *testing.T) {
	plain := `{"type":"url_verification","challenge":"abc","token":"vt"}`
	enc := testEncrypt(t, plain, "test-key")
	got, err := feishuDecrypt(enc, "test-key")
	if err != nil || got != plain {
		t.Fatalf("decrypt: got=%q err=%v, want %q", got, err, plain)
	}
	// 错误 key 解出来不等于明文（PKCS7 去填充可能报错或乱码，总之不等）
	if bad, err := feishuDecrypt(enc, "wrong-key"); err == nil && bad == plain {
		t.Fatal("wrong key should not yield the plaintext")
	}
	// 边界：非法 base64 / 空串 / 截断密文 → error
	for _, bad := range []string{"", "!!!notbase64!!!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := feishuDecrypt(bad, "test-key"); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
