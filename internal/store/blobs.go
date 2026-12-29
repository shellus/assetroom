package store

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// BlobStore 管理 <dataDir>/blobs 下的内容寻址不可变文件块。
type BlobStore struct {
	rootDir string
	tmpDir  string
}

func NewBlobStore(dataDir string) (*BlobStore, error) {
	root := filepath.Join(dataDir, "blobs")
	tmp := filepath.Join(root, ".tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, fmt.Errorf("blobs: 初始化目录失败: %w", err)
	}
	return &BlobStore{rootDir: root, tmpDir: tmp}, nil
}

func (b *BlobStore) blobPath(shaHex string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(shaHex))
	if !sha256HexRE.MatchString(s) {
		return "", WrapBadRequest("无效的 SHA-256 摘要")
	}
	return filepath.Join(b.rootDir, s[:2], s), nil
}

// PutBytes 将内存字节写入内容寻址存储。
func (b *BlobStore) PutBytes(data []byte, maxBytes int64) (string, int64, error) {
	return b.PutStream(bytes.NewReader(data), maxBytes)
}

// PutStream 流式读取数据、校验 maxBytes 上限并按 SHA-256 原子去重落盘。
func (b *BlobStore) PutStream(r io.Reader, maxBytes int64) (string, int64, error) {
	if maxBytes <= 0 {
		return "", 0, WrapBadRequest("maxBytes 必须大于 0")
	}
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return "", 0, err
	}
	tmpPath := filepath.Join(b.tmpDir, ".blob-"+hex.EncodeToString(rnd)+".tmp")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("blobs: 创建临时文件失败: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	lr := &io.LimitedReader{R: r, N: maxBytes + 1}
	written, copyErr := io.Copy(io.MultiWriter(f, h), lr)
	if copyErr != nil {
		_ = f.Close()
		return "", 0, fmt.Errorf("blobs: 写入文件块失败: %w", copyErr)
	}
	if written > maxBytes {
		_ = f.Close()
		return "", 0, fmt.Errorf("%w: 单个文件大小超过上限 %d 字节", ErrPayloadTooLarge, maxBytes)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}

	shaHex := hex.EncodeToString(h.Sum(nil))
	destPath, err := b.blobPath(shaHex)
	if err != nil {
		return "", 0, err
	}
	if info, serr := os.Stat(destPath); serr == nil && !info.IsDir() && info.Size() == written {
		// 内容寻址命中既有块，直接复用
		return shaHex, written, nil
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		if info, serr := os.Stat(destPath); serr == nil && !info.IsDir() && info.Size() == written {
			return shaHex, written, nil
		}
		return "", 0, fmt.Errorf("blobs: 原子落盘失败: %w", err)
	}
	cleanup = false
	return shaHex, written, nil
}

// Open 只读打开指定 SHA-256 的文件块。
func (b *BlobStore) Open(shaHex string) (*os.File, int64, error) {
	p, err := b.blobPath(shaHex)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

func normalizeFileMode(mode uint32) uint32 {
	if mode == 0 {
		return 0o644
	}
	perm := mode & 0o777
	if perm == 0o600 {
		return 0o600
	}
	if perm&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

// ReadArchiveTarGz 安全解包 .tar.gz 流至内容寻址存储，返回排序后的文件清单。
func (b *BlobStore) ReadArchiveTarGz(kind AssetKind, r io.Reader, maxFileBytes, maxArchiveBytes int64) ([]FileEntry, error) {
	if maxArchiveBytes < maxFileBytes {
		maxArchiveBytes = maxFileBytes
	}
	compLimited := &io.LimitedReader{R: r, N: maxArchiveBytes + 1}
	gz, err := gzip.NewReader(compLimited)
	if err != nil {
		return nil, WrapBadRequest("无效的 gzip 归档流")
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var totalBytes int64
	seen := make(map[string]bool)
	entries := make([]FileEntry, 0, 16)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if compLimited.N <= 0 {
				return nil, fmt.Errorf("%w: 归档压缩流超过上限 %d 字节", ErrPayloadTooLarge, maxArchiveBytes)
			}
			return nil, WrapBadRequest("解析 tar 归档失败")
		}

		switch hdr.Typeflag {
		case tar.TypeDir, tar.TypeXGlobalHeader, tar.TypeXHeader:
			// 目录头本身不落盘，但对 deploy 仍检查是否包含非法目录名
			if hdr.Typeflag == tar.TypeDir {
				trimmed := strings.Trim(strings.ReplaceAll(hdr.Name, "\\", "/"), "/")
				trimmed = strings.TrimPrefix(trimmed, "./")
				trimmed = strings.Trim(trimmed, "/")
				if trimmed != "" && trimmed != "." {
					if _, cerr := CleanRelativeFilePath(kind, trimmed); cerr != nil {
						return nil, cerr
					}
				}
			}
			continue
		case tar.TypeReg, tar.TypeRegA:
			// 允许普通文件
		default:
			return nil, WrapBadRequest("归档仅允许包含普通文件与目录，拒绝符号链接或特殊文件")
		}

		cleanPath, err := CleanRelativeFilePath(kind, hdr.Name)
		if err != nil {
			return nil, err
		}
		// 忽略环境端本地状态追踪文件
		if cleanPath == ".assetroom-state.json" || strings.HasSuffix(cleanPath, "/.assetroom-state.json") {
			continue
		}
		if seen[cleanPath] {
			return nil, WrapBadRequest(fmt.Sprintf("归档中存在重复文件路径 %q", cleanPath))
		}
		seen[cleanPath] = true

		if hdr.Size > maxFileBytes {
			return nil, fmt.Errorf("%w: 文件 %q 超过单文件上限 %d 字节", ErrPayloadTooLarge, cleanPath, maxFileBytes)
		}
		remainingArchive := maxArchiveBytes - totalBytes
		if remainingArchive < 0 || hdr.Size > remainingArchive {
			return nil, fmt.Errorf("%w: 归档解压总大小超过上限 %d 字节", ErrPayloadTooLarge, maxArchiveBytes)
		}
		perFileMax := maxFileBytes
		if remainingArchive < perFileMax {
			perFileMax = remainingArchive
		}

		shaHex, written, err := b.PutStream(tr, perFileMax)
		if err != nil {
			return nil, err
		}
		totalBytes += written
		if totalBytes > maxArchiveBytes {
			return nil, fmt.Errorf("%w: 归档解压总大小超过上限 %d 字节", ErrPayloadTooLarge, maxArchiveBytes)
		}

		entries = append(entries, FileEntry{
			Path:   cleanPath,
			SHA256: shaHex,
			Size:   written,
			Mode:   normalizeFileMode(uint32(hdr.Mode)),
		})
	}

	if compLimited.N <= 0 {
		return nil, fmt.Errorf("%w: 归档压缩流超过上限 %d 字节", ErrPayloadTooLarge, maxArchiveBytes)
	}
	if len(entries) == 0 {
		return nil, WrapBadRequest("归档不包含任何有效文件")
	}
	if kind == KindFile && len(entries) > 1 {
		return nil, WrapBadRequest("file 类型资产只能包含单个文件，多文件请使用 deploy 或 skill")
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries, nil
}

// WriteArchiveTarGz 将文件清单打包写入标准 .tar.gz 流。
func (b *BlobStore) WriteArchiveTarGz(w io.Writer, files []FileEntry, modTime time.Time) error {
	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	if modTime.IsZero() {
		modTime = time.Unix(1700000000, 0).UTC()
	}

	sorted := make([]FileEntry, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Path < sorted[j].Path
	})

	for _, fe := range sorted {
		f, size, err := b.Open(fe.SHA256)
		if err != nil {
			return fmt.Errorf("读取文件块 %s (%s) 失败: %w", fe.Path, fe.SHA256, err)
		}
		hdr := &tar.Header{
			Name:     fe.Path,
			Mode:     int64(normalizeFileMode(fe.Mode)),
			Size:     size,
			ModTime:  modTime.UTC(),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = f.Close()
			return err
		}
		if _, err := io.Copy(tw, f); err != nil {
			_ = f.Close()
			return err
		}
		_ = f.Close()
	}
	return nil
}
