// 本文件使用 Argon2id 对用户密码进行加盐哈希与恒定时间校验，采用标准 PHC 编码格式存储。

package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id 基线参数：19 MiB 内存、2 轮迭代、单线程、32 字节输出与 16 字节随机盐。
const (
	argon2Time      uint32 = 2
	argon2MemoryKiB uint32 = 19 * 1024
	argon2Threads   uint8  = 1
	argon2KeyLen    uint32 = 32
	argon2SaltLen          = 16
)

// dummyArgon2Salt 供查无此用户时做等成本计算，避免通过登录响应耗时枚举已注册用户名。
var dummyArgon2Salt = []byte("aether-dummy-slt")

// hashPassword 生成随机盐并用 Argon2id 派生密钥，返回标准 PHC 编码字符串。
func hashPassword(password string) (string, error) {
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	derived := argon2.IDKey([]byte(password), salt, argon2Time, argon2MemoryKiB, argon2Threads, argon2KeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argon2MemoryKiB,
		argon2Time,
		argon2Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(derived),
	), nil
}

// verifyPassword 解析已存储的 Argon2id PHC 字符串并以恒定时间比对明文密码；格式异常时直接返回 false。
func verifyPassword(encodedHash, password string) bool {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false
	}
	memoryKiB, iterations, threads, ok := parseArgon2Params(parts[3])
	if !ok {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return false
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedHash) < 16 || len(expectedHash) > 64 {
		return false
	}
	actualHash := argon2.IDKey([]byte(password), salt, iterations, memoryKiB, threads, uint32(len(expectedHash)))
	return subtle.ConstantTimeCompare(actualHash, expectedHash) == 1
}

// dummyVerifyPassword 执行一次同参数 Argon2id 计算，拉平未知用户名与错误密码的响应耗时。
func dummyVerifyPassword(password string) {
	_ = argon2.IDKey([]byte(password), dummyArgon2Salt, argon2Time, argon2MemoryKiB, argon2Threads, argon2KeyLen)
}

// parseArgon2Params 解析 PHC 参数段 m=<memory>,t=<time>,p=<threads> 并限制合理范围。
func parseArgon2Params(raw string) (uint32, uint32, uint8, bool) {
	fields := strings.Split(raw, ",")
	if len(fields) != 3 {
		return 0, 0, 0, false
	}
	mText, okM := strings.CutPrefix(fields[0], "m=")
	tText, okT := strings.CutPrefix(fields[1], "t=")
	pText, okP := strings.CutPrefix(fields[2], "p=")
	if !okM || !okT || !okP {
		return 0, 0, 0, false
	}
	memoryKiB, errM := strconv.ParseUint(mText, 10, 32)
	iterations, errT := strconv.ParseUint(tText, 10, 32)
	threads, errP := strconv.ParseUint(pText, 10, 8)
	if errM != nil || errT != nil || errP != nil {
		return 0, 0, 0, false
	}
	if memoryKiB < 1024 || memoryKiB > 512*1024 || iterations < 1 || iterations > 16 || threads < 1 || threads > 8 {
		return 0, 0, 0, false
	}
	return uint32(memoryKiB), uint32(iterations), uint8(threads), true
}
