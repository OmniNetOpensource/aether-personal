// 本文件封装朗读语音的 R2 确定性对象缓存：按用户、消息与文本哈希检查或上传 WAV 文件，并签发 24 小时私有播放链接。

package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
)

const speechPresignTTL = 24 * time.Hour

// SpeechObjectKey 生成朗读音频在私有 R2 中的确定性对象键，隔离在用户专属 speech 子目录下。
func SpeechObjectKey(userID, messageID uuid.UUID, model, voice, textHash string) string {
	cleanModel := sanitizeKeySegment(model)
	cleanVoice := sanitizeKeySegment(voice)
	return "aether-chat/" + userID.String() + "/speech/" + messageID.String() + "/" + cleanModel + "_" + cleanVoice + "_" + textHash + ".wav"
}

// SpeechURLIfExists 检查确定性朗读音频是否已缓存于私有 R2；命中时直接本地签发 24 小时播放链接。
func (s *Store) SpeechURLIfExists(ctx context.Context, key string) (string, bool, error) {
	client, bucket, err := s.client()
	if err != nil {
		return "", false, err
	}
	_, err = client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isObjectNotFound(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("检查 R2 朗读缓存失败: %w", err)
	}
	signedURL, err := presignSpeechGet(ctx, client, bucket, key)
	if err != nil {
		return "", false, err
	}
	return signedURL, true, nil
}

// PutSpeech 将合成完成的 WAV 音频写入私有 R2 并返回 24 小时可拖动播放链接。
func (s *Store) PutSpeech(ctx context.Context, key string, wav []byte) (string, error) {
	if len(wav) == 0 {
		return "", fmt.Errorf("朗读音频不能为空")
	}
	client, bucket, err := s.client()
	if err != nil {
		return "", err
	}
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(wav),
		ContentLength: aws.Int64(int64(len(wav))),
		ContentType:   aws.String("audio/wav"),
		CacheControl:  aws.String(privateCacheControl),
	})
	if err != nil {
		return "", fmt.Errorf("上传 R2 朗读缓存失败: %w", err)
	}
	return presignSpeechGet(ctx, client, bucket, key)
}

// presignSpeechGet 签发带 audio/wav 响应头的私有 GET 链接，浏览器原生 audio 可直连 R2 并通过 Range 拖动进度。
func presignSpeechGet(ctx context.Context, client *s3.Client, bucket, key string) (string, error) {
	result, err := s3.NewPresignClient(client).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket:              aws.String(bucket),
		Key:                 aws.String(key),
		ResponseContentType: aws.String("audio/wav"),
	}, func(o *s3.PresignOptions) { o.Expires = speechPresignTTL })
	if err != nil {
		return "", fmt.Errorf("生成 R2 朗读播放链接失败: %w", err)
	}
	return result.URL, nil
}

// isObjectNotFound 兼容 S3 / R2 的 NotFound、NoSuchKey 与 404 状态码，仅把明确的“对象不存在”视为缓存未命中。
func isObjectNotFound(err error) bool {
	var notFound *types.NotFound
	if errors.As(err, &notFound) {
		return true
	}
	var noSuchKey *types.NoSuchKey
	if errors.As(err, &noSuchKey) {
		return true
	}
	var responseErr interface{ HTTPStatusCode() int }
	return errors.As(err, &responseErr) && responseErr.HTTPStatusCode() == http.StatusNotFound
}

func sanitizeKeySegment(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}
