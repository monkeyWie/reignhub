package hubui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"sync"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/attachmentcache"
	"golang.org/x/sync/errgroup"
)

const downloadChunkSize = 48 << 10
const chunksPerDownloadBlock = 32

// Persist runs of chunks together. Only an interrupted block needs individual
// keys, so overlapping attempts cannot replace one another's received chunks.
type downloadParts struct {
	state          *State
	target, prefix string
	generation     uint64
}

func newDownloadParts(s *State, target, provider, session string, a Object) downloadParts {
	identity, _ := json.Marshal([]string{provider, session, str(a, "id"), str(a, "sha256"), strconv.FormatInt(number(a, "size"), 10)})
	return downloadParts{s, target, attachmentcache.CheckpointPrefix + hashBytes(identity) + "/", s.cacheGeneration.Load()}
}

func (p downloadParts) put(ctx context.Context, key string, b []byte) error {
	return p.state.putAttachmentCache(ctx, p.generation, p.target, key, b)
}

func (p downloadParts) discard(ctx context.Context) {
	_, _ = p.state.api.Call(ctx, "client.assetCache.removePrefix", Object{"key": p.prefix}, p.target, nil)
}

func (p downloadParts) load(ctx context.Context, key string, dest []byte) bool {
	data := p.state.cachedAttachmentBytes(ctx, p.target, key, "")
	if len(data) != len(dest) || len(data) == 0 {
		return false
	}
	copy(dest, data)
	return true
}

type fetchChunk func(context.Context, int64, []byte) error

// Ranges within a block may arrive in any order. Drain a whole block to the
// destination before reusing the buffer or scheduling the next block.
// Persist completed multi-block checkpoints asynchronously (at most one block
// in flight) so disk/SQLite writes overlap with downloading the next block.
func (p downloadParts) writeTo(ctx context.Context, dst io.Writer, size int64, fetch fetchChunk, progress func(int64, int64)) error {
	buf := make([]byte, min(size, int64(chunksPerDownloadBlock*downloadChunkSize)))
	var pendingCheckpoint chan struct{}
	waitCheckpoint := func() {
		if pendingCheckpoint != nil {
			<-pendingCheckpoint
			pendingCheckpoint = nil
		}
	}
	defer waitCheckpoint()

	checkCache := p.state != nil
	for start := int64(0); start < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		block := buf[:min(int64(len(buf)), size-start)]
		key := p.prefix + strconv.FormatInt(start, 10)
		fromCache := checkCache && p.load(ctx, key, block)
		if fromCache {
			progress(start+int64(len(block)), size)
		} else {
			hadSparse, err := p.readBlock(ctx, key, block, start, size, checkCache, fetch, progress)
			if err != nil {
				return err
			}
			if !hadSparse {
				// Blocks are written sequentially; once we hit an uncached
				// block with no partial entries, later blocks cannot have
				// checkpoints either. Skip per-block cache round trips.
				checkCache = false
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// A single-block download goes directly to the selected destination.
		// Overlap multi-block checkpoint persistence with the next block's reads.
		if !fromCache && p.state != nil && size > int64(len(block)) {
			waitCheckpoint()
			snapshot := append([]byte(nil), block...)
			done := make(chan struct{})
			pendingCheckpoint = done
			go func(k string, data []byte) {
				defer close(done)
				_ = p.put(ctx, k, data)
			}(key, snapshot)
		}
		n, err := dst.Write(block)
		if err != nil {
			return err
		}
		if n != len(block) {
			return io.ErrShortWrite
		}
		start += int64(n)
	}
	return ctx.Err()
}

func (p downloadParts) readBlock(ctx context.Context, key string, block []byte, start, size int64, checkCache bool, fetch fetchChunk, progress func(int64, int64)) (bool, error) {
	// Read the sparse entries only if an earlier attempt saved some.
	sparse := checkCache && p.state != nil && len(p.state.cachedAttachmentBytes(ctx, p.target, key+"/partial", "")) != 0
	hadSparse := sparse
	received := start
	report := func(n int) { received += int64(n); progress(received, size) }
	filled := make([]bool, (len(block)+downloadChunkSize-1)/downloadChunkSize)
	var mu sync.Mutex
	group, readCtx := errgroup.WithContext(ctx)
	group.SetLimit(maxTransferChunksPerFile)
	for i := range filled {
		if readCtx.Err() != nil {
			break
		}
		from := i * downloadChunkSize
		dest := block[from:min(from+downloadChunkSize, len(block))]
		get := func() error {
			if !(sparse && p.load(readCtx, key+"/"+strconv.Itoa(i), dest)) {
				if err := fetch(readCtx, start+int64(from), dest); err != nil {
					return err
				}
			}
			mu.Lock()
			filled[i] = true
			report(len(dest))
			mu.Unlock()
			return nil
		}
		// Establish source metadata before issuing the parallel range reads.
		if start == 0 && i == 0 {
			if err := get(); err != nil {
				return hadSparse, err
			}
		} else {
			group.Go(get)
		}
	}
	err := group.Wait()
	if ctx.Err() != nil {
		return hadSparse, ctx.Err()
	}
	if err != nil {
		if p.state != nil {
			for i, ok := range filled {
				if !ok {
					continue
				}
				from := i * downloadChunkSize
				if e := p.put(ctx, key+"/"+strconv.Itoa(i), block[from:min(from+downloadChunkSize, len(block))]); e == nil && !sparse {
					sparse = p.put(ctx, key+"/partial", []byte{1}) == nil
				}
			}
		}
		return hadSparse, err
	}
	return hadSparse, nil
}

func acceptDownloadChunk(r Object, chunk []byte, offset, size int64, digest string, dest []byte) error {
	if number(r, "offset") != offset || number(r, "size") != size || str(r, "sha256") != digest {
		return fmt.Errorf("%s", locales.Current().AttachmentTransferChanged())
	}
	if len(chunk) != len(dest) || flag(r, "eof") != (offset+int64(len(chunk)) == size) {
		return fmt.Errorf("%s", locales.Current().AttachmentChunkInvalid())
	}
	copy(dest, chunk)
	return nil
}
