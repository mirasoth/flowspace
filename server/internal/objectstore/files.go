// Package objectstore implements workspace content-tree operations on
// S3-compatible object storage (MinIO). Single-bucket layout (RFC-001 §7):
//
//	<bucket>/workspaces/<workspaceId>/<relpath>              user content trees
//	<bucket>/workspaces/<workspaceId>/.workspace/manifest    engine commit record
//	<bucket>/system/engine/…                                 legacy engine sync state
//
// The content tree is shared between the file API (user writes) and the
// agent executor's checkpoint mirror (agent writes) — one workspace, one
// tree. Hidden key spaces (.workspace/, .soothe/, plus any deployment-specific
// FLOWSPACE_HIDDEN_DIRS entries) and the legacy system/ subtree are
// service-private and never exposed through the file API.
package objectstore

import (
	"context"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// ErrInvalidPath is returned for unsafe or malformed workspace-relative paths.
// It wraps the domain-level ErrInvalid.
var ErrInvalidPath = fmt.Errorf("objectstore: invalid path: %w", domainerr.ErrInvalid)

// ErrNotFound is returned when a key or prefix has no objects.
// It wraps the domain-level ErrNotFound.
var ErrNotFound = fmt.Errorf("objectstore: not found: %w", domainerr.ErrNotFound)

// ErrBucketMissing is returned when the content bucket does not exist.
// It wraps the domain-level ErrUnavailable.
var ErrBucketMissing = fmt.Errorf("objectstore: content bucket missing: %w", domainerr.ErrUnavailable)

// Options configures the S3 client.
type Options struct {
	Endpoint     string
	AccessKey    string
	SecretKey    string
	Bucket       string
	UseSSL       bool
	Region       string
	BucketLookup string // "auto" (default), "dns" (virtual-hosted-style), "path" (path-style)
	// HiddenDirs extends the built-in hidden directory list. Names are
	// single path segments; the built-in engine dirs are always hidden.
	HiddenDirs []string
}

// Service wraps a minio client with workspace content-tree operations.
type Service struct {
	cli    *minio.Client
	bucket string
	hidden []string
}

// New builds the client and verifies the content bucket exists.
func New(ctx context.Context, o Options) (*Service, error) {
	lookup := minio.BucketLookupAuto
	switch strings.ToLower(o.BucketLookup) {
	case "dns", "virtual", "virtual-hosted", "off":
		lookup = minio.BucketLookupDNS
	case "path", "on":
		lookup = minio.BucketLookupPath
	}
	cli, err := minio.New(o.Endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(o.AccessKey, o.SecretKey, ""),
		Secure:       o.UseSSL,
		Region:       o.Region,
		BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("objectstore: client: %w", err)
	}
	exists, err := cli.BucketExists(ctx, o.Bucket)
	if err != nil {
		return nil, fmt.Errorf("objectstore: bucket check: %w", err)
	}
	if !exists {
		return nil, ErrBucketMissing
	}
	return &Service{cli: cli, bucket: o.Bucket, hidden: NormalizeHiddenDirs(o.HiddenDirs)}, nil
}

// BucketName returns the content bucket name.
func (s *Service) BucketName() string { return s.bucket }

// HiddenDirs returns the effective hidden directory names.
func (s *Service) HiddenDirs() []string { return append([]string(nil), s.hidden...) }

// CleanRelPath validates and normalizes a workspace-relative path.
// "" is the workspace root. Absolute paths and ".." traversal are rejected;
// interior "//", "." segments and trailing slashes are normalized — mirrors
// the engine-side (soothe/flowjet) key whitelist.
func CleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", nil
	}
	if strings.Contains(p, "\x00") {
		return "", ErrInvalidPath
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", ErrInvalidPath
		}
	}
	if len(p) > 1024 {
		return "", ErrInvalidPath
	}
	cleaned := path.Clean("/" + p) // forces absolute-safe normalization
	return strings.TrimPrefix(cleaned, "/"), nil
}

// keyOf builds the object key for a workspace-relative path.
func (s *Service) keyOf(workspaceID, rel string) string {
	return "workspaces/" + workspaceID + "/" + rel
}

// EngineDir is the original reserved engine-private directory at the root of
// every workspace content tree (single-root sync, RFC-001 §7 / IG-CORE-011):
// the sync engine stores its commit record at <EngineDir>/manifest.json.
const EngineDir = ".workspace"

// SootheDir is the flowjet/soothe server's own state directory, also written
// into the shared workspace tree by the single-root sync engine (it holds,
// among other things, .soothe/manifest.json). Like EngineDir it is service
// state, not user content, and must never be listed or mutated through the
// file API.
const SootheDir = ".soothe"

// BuiltinHiddenDirs are always hidden regardless of deployment config.
// FLOWSPACE_HIDDEN_DIRS (chart: flowjet.hiddenDirs) extends this list.
var BuiltinHiddenDirs = []string{EngineDir, SootheDir}

// NormalizeHiddenDirs validates configured names and returns the effective
// list. Names are single path segments (no slashes, no traversal); duplicates
// are dropped and the built-ins are always present.
func NormalizeHiddenDirs(extra []string) []string {
	seen := make(map[string]struct{}, len(BuiltinHiddenDirs)+len(extra))
	out := make([]string, 0, len(BuiltinHiddenDirs)+len(extra))
	add := func(name string) bool {
		name = strings.Trim(strings.TrimSpace(name), "/")
		if name == "" || name == "." || name == ".." ||
			strings.ContainsAny(name, "/\\\x00") || !strings.HasPrefix(name, ".") {
			return false
		}
		if _, ok := seen[name]; ok {
			return false
		}
		seen[name] = struct{}{}
		out = append(out, name)
		return true
	}
	for _, name := range BuiltinHiddenDirs {
		add(name)
	}
	for _, name := range extra {
		add(name)
	}
	return out
}

// IsHiddenRelPath reports whether any segment of a workspace-relative path
// addresses a hidden directory. Segment-wise matching also covers recursive
// listings and paths below a folder (e.g. docs/.soothe/x).
func IsHiddenRelPath(rel string, hidden []string) bool {
	rel = strings.Trim(strings.TrimSpace(rel), "/")
	if rel == "" {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		for _, name := range hidden {
			if seg == name {
				return true
			}
		}
	}
	return false
}

func (s *Service) isHiddenRelPath(rel string) bool {
	return IsHiddenRelPath(rel, s.hidden)
}

// dirMarkerKey is the zero-byte object that pins an empty directory.
func (s *Service) dirMarkerKey(workspaceID, rel string) string {
	return s.keyOf(workspaceID, rel) + "/"
}

// List returns one directory level (or the whole subtree with recursive).
// A path pointing at a single file returns that file's entry only.
// Hidden (engine-private) directories are never listed, at any depth, and
// reads addressed at them report as not found.
func (s *Service) List(ctx context.Context, workspaceID, rel string, recursive bool) ([]gen.FileEntry, error) {
	rel, err := CleanRelPath(rel)
	if err != nil {
		return nil, err
	}
	if s.isHiddenRelPath(rel) {
		return nil, ErrNotFound
	}

	// Single-file stat: exact key hit short-circuits.
	if rel != "" && !strings.HasSuffix(rel, "/") {
		if entry, ok, err := s.statFile(ctx, workspaceID, rel); err != nil {
			return nil, err
		} else if ok {
			return []gen.FileEntry{entry}, nil
		}
	}

	prefix := s.keyOf(workspaceID, rel)
	if rel != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	var entries []gen.FileEntry
	seenDirs := map[string]bool{}

	for object := range s.cli.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix:    prefix,
		Recursive: recursive,
	}) {
		if object.Err != nil {
			return nil, object.Err
		}
		key := object.Key
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		rest := key[len(prefix):]
		if rest == "" {
			continue // the root marker itself
		}
		// Filter on the full workspace-relative path so recursive listings
		// and nested folders cannot leak a hidden directory's contents.
		if s.isHiddenRelPath(joinRel(rel, strings.TrimSuffix(rest, "/"))) {
			continue
		}
		if strings.HasSuffix(rest, "/") {
			// explicit directory marker
			dir := strings.TrimSuffix(rest, "/")
			if dir == "" {
				continue
			}
			if !seenDirs[dir] {
				seenDirs[dir] = true
				entries = append(entries, gen.FileEntry{
					Path: joinRel(rel, dir), Type: gen.Directory,
				})
			}
			continue
		}
		if !recursive {
			if idx := strings.Index(rest, "/"); idx >= 0 {
				// virtual directory from key prefix
				dir := rest[:idx]
				if !seenDirs[dir] {
					seenDirs[dir] = true
					entries = append(entries, gen.FileEntry{
						Path: joinRel(rel, dir), Type: gen.Directory,
					})
				}
				continue
			}
		}
		entries = append(entries, gen.FileEntry{
			Path: joinRel(rel, rest),
			Type: gen.File,
			Size: int64Ptr(object.Size),
		})
	}

	if entries == nil && rel != "" {
		return nil, ErrNotFound
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// statFile looks up one exact file key.
func (s *Service) statFile(ctx context.Context, workspaceID, rel string) (gen.FileEntry, bool, error) {
	objInfo, err := s.cli.StatObject(ctx, s.bucket, s.keyOf(workspaceID, rel), minio.StatObjectOptions{})
	if err != nil {
		resp := minio.ToErrorResponse(err)
		if resp.Code == "NoSuchKey" {
			return gen.FileEntry{}, false, nil
		}
		return gen.FileEntry{}, false, err
	}
	return gen.FileEntry{
		Path:         rel,
		Type:         gen.File,
		Size:         int64Ptr(objInfo.Size),
		LastModified: &objInfo.LastModified,
	}, true, nil
}

func joinRel(base, rest string) string {
	if base == "" {
		return rest
	}
	return base + "/" + rest
}

func int64Ptr(v int64) *int64 { return &v }

// Upload stores content at the given workspace-relative path.
// Writes into a hidden directory are rejected.
func (s *Service) Upload(ctx context.Context, workspaceID, rel string, r io.Reader, size int64) (gen.FileEntry, error) {
	rel, err := CleanRelPath(rel)
	if err != nil {
		return gen.FileEntry{}, err
	}
	if rel == "" {
		return gen.FileEntry{}, ErrInvalidPath
	}
	if s.isHiddenRelPath(rel) {
		return gen.FileEntry{}, ErrInvalidPath // hidden directory is reserved
	}
	// Never overwrite a directory marker position.
	if _, ok, err := s.statFile(ctx, workspaceID, rel); err != nil {
		return gen.FileEntry{}, err
	} else if ok {
		if err := s.removeExact(ctx, s.keyOf(workspaceID, rel)); err != nil {
			return gen.FileEntry{}, err
		}
	}
	info, err := s.cli.PutObject(ctx, s.bucket, s.keyOf(workspaceID, rel), r, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		return gen.FileEntry{}, err
	}
	now := info.LastModified.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return gen.FileEntry{
		Path:         rel,
		Type:         gen.File,
		Size:         int64Ptr(info.Size),
		LastModified: &now,
	}, nil
}

// Open streams the file at the given path. Engine-private paths report as
// not found (they are not user-visible content).
func (s *Service) Open(ctx context.Context, workspaceID, rel string) (io.ReadCloser, int64, error) {
	rel, err := CleanRelPath(rel)
	if err != nil {
		return nil, 0, err
	}
	if rel == "" {
		return nil, 0, ErrInvalidPath
	}
	if s.isHiddenRelPath(rel) {
		return nil, 0, ErrNotFound
	}
	obj, err := s.cli.GetObject(ctx, s.bucket, s.keyOf(workspaceID, rel), minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, err
	}
	// Force a HEAD so missing keys surface here rather than on first read.
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		resp := minio.ToErrorResponse(err)
		if resp.Code == "NoSuchKey" {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	return obj, info.Size, nil
}

// Mkdir pins an empty directory with a zero-byte marker. Writes into the
// hidden directories are rejected.
func (s *Service) Mkdir(ctx context.Context, workspaceID, rel string) error {
	rel, err := CleanRelPath(rel)
	if err != nil {
		return err
	}
	if rel == "" {
		return ErrInvalidPath
	}
	if s.isHiddenRelPath(rel) {
		return ErrInvalidPath // hidden directory is reserved
	}
	_, err = s.cli.PutObject(ctx, s.bucket, s.dirMarkerKey(workspaceID, rel), strings.NewReader(""), 0,
		minio.PutObjectOptions{ContentType: "application/x-directory"})
	return err
}

// Move copies then deletes, recursively for directories. Moves touching
// hidden directories (source or destination) are rejected.
func (s *Service) Move(ctx context.Context, workspaceID, fromRel, toRel string) error {
	fromRel, err := CleanRelPath(fromRel)
	if err != nil {
		return err
	}
	toRel, err = CleanRelPath(toRel)
	if err != nil {
		return err
	}
	if fromRel == "" || toRel == "" {
		return ErrInvalidPath
	}
	if s.isHiddenRelPath(fromRel) || s.isHiddenRelPath(toRel) {
		return ErrInvalidPath // hidden directory is reserved
	}
	if fromRel == toRel {
		return nil
	}
	// Reject moving a path into its own subtree (a/b → a/b/c).
	if strings.HasPrefix(toRel+"/", fromRel+"/") {
		return ErrInvalidPath
	}

	// Exact file hit?
	if _, ok, err := s.statFile(ctx, workspaceID, fromRel); err != nil {
		return err
	} else if ok {
		// Remove destination if it exists as an exact file.
		_ = s.removeExact(ctx, s.keyOf(workspaceID, toRel))
		if _, err := s.cli.CopyObject(ctx,
			minio.CopyDestOptions{Bucket: s.bucket, Object: s.keyOf(workspaceID, toRel)},
			minio.CopySrcOptions{Bucket: s.bucket, Object: s.keyOf(workspaceID, fromRel)}); err != nil {
			return err
		}
		return s.removeExact(ctx, s.keyOf(workspaceID, fromRel))
	}

	// Directory move: list prefix, copy each key, then batch-delete.
	srcPrefix := s.keyOf(workspaceID, fromRel) + "/"
	dstPrefix := s.keyOf(workspaceID, toRel) + "/"

	var keys []string
	for object := range s.cli.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix: srcPrefix, Recursive: true,
	}) {
		if object.Err != nil {
			return object.Err
		}
		keys = append(keys, object.Key)
	}
	if len(keys) == 0 {
		// Maybe it is an explicit empty-dir marker at exactly fromRel.
		marker := s.dirMarkerKey(workspaceID, fromRel)
		if _, err := s.cli.StatObject(ctx, s.bucket, marker, minio.StatObjectOptions{}); err != nil {
			resp := minio.ToErrorResponse(err)
			if resp.Code == "NoSuchKey" {
				return ErrNotFound
			}
			return err
		}
		if _, err := s.cli.CopyObject(ctx,
			minio.CopyDestOptions{Bucket: s.bucket, Object: s.dirMarkerKey(workspaceID, toRel)},
			minio.CopySrcOptions{Bucket: s.bucket, Object: marker}); err != nil {
			return err
		}
		return s.removeExact(ctx, marker)
	}

	for _, key := range keys {
		dst := dstPrefix + strings.TrimPrefix(key, srcPrefix)
		if _, err := s.cli.CopyObject(ctx,
			minio.CopyDestOptions{Bucket: s.bucket, Object: dst},
			minio.CopySrcOptions{Bucket: s.bucket, Object: key}); err != nil {
			return err
		}
	}
	return s.DeletePrefix(ctx, workspaceID, fromRel)
}

// Delete removes one file, or a whole subtree when recursive is set.
// Deletes of hidden directories are rejected.
func (s *Service) Delete(ctx context.Context, workspaceID, rel string, recursive bool) error {
	rel, err := CleanRelPath(rel)
	if err != nil {
		return err
	}
	if rel == "" {
		return ErrInvalidPath // refuse to delete the workspace root
	}
	if s.isHiddenRelPath(rel) {
		return ErrInvalidPath // hidden directory is reserved
	}

	if _, ok, err := s.statFile(ctx, workspaceID, rel); err != nil {
		return err
	} else if ok {
		return s.removeExact(ctx, s.keyOf(workspaceID, rel))
	}

	// Directory: only with recursive.
	prefix := s.keyOf(workspaceID, rel) + "/"
	var keys []string
	for object := range s.cli.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix: prefix, Recursive: true,
	}) {
		if object.Err != nil {
			return object.Err
		}
		keys = append(keys, object.Key)
	}
	if len(keys) == 0 {
		// explicit empty-dir marker?
		if err := s.removeExact(ctx, s.dirMarkerKey(workspaceID, rel)); err == nil {
			return nil
		}
		return ErrNotFound
	}
	if !recursive {
		return ErrInvalidPath // directory delete requires recursive
	}
	return s.deleteKeys(ctx, keys)
}

func (s *Service) removeExact(ctx context.Context, key string) error {
	return s.cli.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

func (s *Service) deleteKeys(ctx context.Context, keys []string) error {
	return s.deleteKeysBucket(ctx, s.bucket, keys)
}

func (s *Service) deleteKeysBucket(ctx context.Context, bucket string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	ch := make(chan minio.ObjectInfo)
	go func() {
		defer close(ch)
		for _, k := range keys {
			ch <- minio.ObjectInfo{Key: k}
		}
	}()
	for rerr := range s.cli.RemoveObjects(ctx, bucket, ch, minio.RemoveObjectsOptions{}) {
		return rerr.Err
	}
	return nil
}

// DeletePrefix removes every object under a workspace (used on workspace
// deletion). rel "" purges the entire workspace prefix.
func (s *Service) DeletePrefix(ctx context.Context, workspaceID, rel string) error {
	rel, err := CleanRelPath(rel)
	if err != nil {
		return err
	}
	prefix := s.keyOf(workspaceID, rel)
	if rel != "" {
		prefix += "/"
	}
	var keys []string
	for object := range s.cli.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix: prefix, Recursive: true,
	}) {
		if object.Err != nil {
			return object.Err
		}
		keys = append(keys, object.Key)
	}
	if len(keys) == 0 {
		return nil
	}
	return s.deleteKeys(ctx, keys)
}

// PurgeWorkspace removes the workspace prefixes from the single bucket
// (called on workspace deletion): the content tree root (which includes
// the engine-private .workspace/ manifest under the single-root layout)
// plus the legacy pre-Stage-C engine state.
func (s *Service) PurgeWorkspace(ctx context.Context, workspaceID string) error {
	if _, err := CleanRelPath(workspaceID); err != nil || workspaceID == "" {
		return ErrInvalidPath
	}
	if err := s.DeletePrefix(ctx, workspaceID, ""); err != nil {
		return err
	}
	// Legacy engine sync state (pre single-root sync, kept as migration
	// cleanup): the old deployment convention pointed
	// FLOWJET_WORKSPACE_SYNC_SOURCE at s3://<bucket>/system/engine, which
	// put per-workspace state at system/engine/runs/<wsId>/ (manifest +
	// checkpoints). Newer state lives under the workspace's own root and
	// is already covered by the DeletePrefix above.
	prefix := "system/engine/runs/" + workspaceID + "/"
	var keys []string
	for object := range s.cli.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix: prefix, Recursive: true,
	}) {
		if object.Err != nil {
			return object.Err
		}
		keys = append(keys, object.Key)
	}
	if len(keys) == 0 {
		return nil
	}
	return s.deleteKeys(ctx, keys)
}
