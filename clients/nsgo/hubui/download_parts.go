package hubui

import (
	"context"

	"encoding/json"
	"fmt"
	"strconv"
	"sync"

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

func (p downloadParts) read(ctx context.Context, out []byte, fetch func(context.Context, int64, []byte) error, progress func(int64, int64)) error {
	for start := 0; start < len(out); start += chunksPerDownloadBlock * downloadChunkSize {
		end := min(start+chunksPerDownloadBlock*downloadChunkSize, len(out))
		key := p.prefix + strconv.Itoa(start)
		block := out[start:end]
		if p.state != nil && p.load(ctx, key, block) {
			progress(int64(end), int64(len(out)))
			continue
		}
		// Read the sparse entries only if an earlier attempt saved some.
		sparse := p.state != nil && len(p.state.cachedAttachmentBytes(ctx, p.target, key+"/partial", "")) != 0
		received := int64(start)
		report := func(n int) { received += int64(n); progress(received, int64(len(out))) }
		filled := make([]bool, (len(block)+downloadChunkSize-1)/downloadChunkSize)
		var mu sync.Mutex
		group, readCtx := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for i := range filled {
			if readCtx.Err() != nil {
				break
			}
			from := i * downloadChunkSize
			dest := block[from:min(from+downloadChunkSize, len(block))]
			get := func() error {
				if !(sparse && p.load(readCtx, key+"/"+strconv.Itoa(i), dest)) {
					if err := fetch(readCtx, int64(start+from), dest); err != nil {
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
					return err
				}
			} else {
				group.Go(get)
			}
		}
		err := group.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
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
			return err
		}
		// A single-block download can go directly to the selected destination.
		if p.state != nil && len(out) > len(block) {
			_ = p.put(ctx, key, block)
		}
	}
	return ctx.Err()
}

func acceptDownloadChunk(r Object, chunk []byte, offset, size int64, digest string, dest []byte) error {
	if number(r, "offset") != offset || number(r, "size") != size || str(r, "sha256") != digest {
		return fmt.Errorf("附件传输发生变化")
	}
	if len(chunk) != len(dest) || flag(r, "eof") != (offset+int64(len(chunk)) == size) {
		return fmt.Errorf("附件分片无效")
	}
	copy(dest, chunk)
	return nil
}
