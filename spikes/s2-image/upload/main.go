// Spike S-2: upload a raw disk image into a new EBS snapshot with the EBS direct API (like coldsnap,
// but with the tag nixda:coordinator, which coldsnap cannot set). Blocks of zeros are not sent.
// Usage: upload -tag spike-s2 IMAGE.img  → prints the snapshot ID.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ebs"
	ebstypes "github.com/aws/aws-sdk-go-v2/service/ebs/types"
)

const blockSize = 512 * 1024 // the only block size of the EBS direct API

func main() {
	tag := flag.String("tag", "spike-s2", "value of the tag nixda:coordinator")
	workers := flag.Int("workers", 32, "parallel PutSnapshotBlock calls")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("usage: upload [-tag T] IMAGE")
	}
	if err := run(context.Background(), flag.Arg(0), *tag, *workers); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, path, tag string, workers int) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	const gib = 1 << 30
	sizeGiB := (st.Size() + gib - 1) / gib

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	c := ebs.NewFromConfig(cfg)

	t0 := time.Now()
	snap, err := c.StartSnapshot(ctx, &ebs.StartSnapshotInput{
		VolumeSize:  aws.Int64(sizeGiB),
		Description: aws.String("nixda spike S-2 " + path),
		Timeout:     aws.Int32(60), // minutes: an unfinished snapshot goes to "error" and is deleted
		Tags: []ebstypes.Tag{
			{Key: aws.String("nixda:coordinator"), Value: aws.String(tag)},
			{Key: aws.String("Name"), Value: aws.String("nixda-" + tag)},
		},
	})
	if err != nil {
		return fmt.Errorf("StartSnapshot: %w", err)
	}
	id := aws.ToString(snap.SnapshotId)
	log.Printf("snapshot %s started (%d GiB)", id, sizeGiB)

	type block struct {
		index int32
		data  []byte
	}
	blocks := make(chan block, workers)
	var sent, skipped atomic.Int64
	var firstErr error
	var once sync.Once
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range blocks {
				sum := sha256.Sum256(b.data)
				_, err := c.PutSnapshotBlock(ctx, &ebs.PutSnapshotBlockInput{
					SnapshotId:        aws.String(id),
					BlockIndex:        aws.Int32(b.index),
					BlockData:         bytes.NewReader(b.data),
					DataLength:        aws.Int32(int32(len(b.data))),
					Checksum:          aws.String(base64.StdEncoding.EncodeToString(sum[:])),
					ChecksumAlgorithm: ebstypes.ChecksumAlgorithmChecksumAlgorithmSha256,
				})
				if err != nil {
					once.Do(func() { firstErr = fmt.Errorf("PutSnapshotBlock %d: %w", b.index, err); cancel() })
					continue
				}
				sent.Add(1)
			}
		}()
	}

	zero := make([]byte, blockSize)
	var index int32
	var readErr error
	for ctx.Err() == nil {
		buf := make([]byte, blockSize)
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			if n < blockSize {
				clear(buf[n:]) // the last block is padded with zeros
			}
			if bytes.Equal(buf, zero) {
				skipped.Add(1)
			} else {
				blocks <- block{index, buf}
			}
			index++
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			readErr = err
			break
		}
	}
	close(blocks)
	wg.Wait()
	if readErr != nil {
		return readErr
	}
	if firstErr != nil {
		return firstErr
	}
	tPut := time.Since(t0)

	if _, err := c.CompleteSnapshot(context.Background(), &ebs.CompleteSnapshotInput{
		SnapshotId:         aws.String(id),
		ChangedBlocksCount: aws.Int32(int32(sent.Load())),
	}); err != nil {
		return fmt.Errorf("CompleteSnapshot: %w", err)
	}
	log.Printf("RESULT blocks sent=%d (%d MiB) zero=%d put=%s total=%s",
		sent.Load(), sent.Load()/2, skipped.Load(), tPut.Round(time.Millisecond), time.Since(t0).Round(time.Millisecond))
	fmt.Println(id)
	return nil
}
