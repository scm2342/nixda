package aws

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ebs"
	ebstypes "github.com/aws/aws-sdk-go-v2/service/ebs/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/scm2342/nixda/internal/config"
)

// TagSource is the store path of the image (the output of packages.worker-image-aws). A second upload of the same
// image finds the AMI by this tag.
const TagSource = "nixda:source"

// EBS is the part of the EBS direct API that the upload uses (*ebs.Client).
type EBS interface {
	StartSnapshot(context.Context, *ebs.StartSnapshotInput, ...func(*ebs.Options)) (*ebs.StartSnapshotOutput, error)
	PutSnapshotBlock(context.Context, *ebs.PutSnapshotBlockInput,
		...func(*ebs.Options)) (*ebs.PutSnapshotBlockOutput, error)
	CompleteSnapshot(context.Context, *ebs.CompleteSnapshotInput,
		...func(*ebs.Options)) (*ebs.CompleteSnapshotOutput, error)
}

// ImageEC2 is the part of the EC2 API for the images (*ec2.Client).
type ImageEC2 interface {
	DescribeImages(context.Context, *ec2.DescribeImagesInput, ...func(*ec2.Options)) (*ec2.DescribeImagesOutput, error)
	DescribeSnapshots(context.Context, *ec2.DescribeSnapshotsInput,
		...func(*ec2.Options)) (*ec2.DescribeSnapshotsOutput, error)
	RegisterImage(context.Context, *ec2.RegisterImageInput, ...func(*ec2.Options)) (*ec2.RegisterImageOutput, error)
	DeregisterImage(context.Context, *ec2.DeregisterImageInput,
		...func(*ec2.Options)) (*ec2.DeregisterImageOutput, error)
	DeleteSnapshot(context.Context, *ec2.DeleteSnapshotInput, ...func(*ec2.Options)) (*ec2.DeleteSnapshotOutput, error)
}

// Images uploads, lists and deletes the worker images (AMIs) of a coordinator (plans/09 §2.3).
type Images struct {
	EBS         EBS
	EC2         ImageEC2
	Coordinator string
	Log         *slog.Logger
	// Parallel is the number of parallel PutSnapshotBlock calls (default 32; S-2).
	Parallel int
	// Sleep waits between the reads of the snapshot state (tests: no wait).
	Sleep func(context.Context, time.Duration) error
	Now   func() time.Time
}

// Image is an AMI of the coordinator.
type Image struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Label     string    `json:"label"`  // the tag nixda:image
	Source    string    `json:"source"` // the tag nixda:source
	Created   time.Time `json:"created"`
	Snapshots []string  `json:"snapshots"`
	UsedBy    []string  `json:"usedBy,omitempty"` // pools
}

// imageInfo is nix-support/image-info.json of the Amazon image of nixpkgs.
type imageInfo struct {
	BootMode string `json:"boot_mode"`
	System   string `json:"system"`
	File     string `json:"file"`
}

const blockSize = 512 * 1024 // the only block size of the EBS direct API

func (im *Images) log() *slog.Logger {
	if im.Log != nil {
		return im.Log
	}
	return slog.Default()
}

func (im *Images) now() time.Time {
	if im.Now != nil {
		return im.Now()
	}
	return time.Now()
}

func (im *Images) sleep(ctx context.Context, d time.Duration) error {
	if im.Sleep != nil {
		return im.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (im *Images) ownFilter(extra ...types.Filter) *ec2.DescribeImagesInput {
	return &ec2.DescribeImagesInput{Owners: []string{"self"}, Filters: append([]types.Filter{
		{Name: aws.String("tag:" + TagCoordinator), Values: []string{im.Coordinator}}}, extra...)}
}

// Upload uploads the image (the output directory of packages.worker-image-aws) and registers it as an AMI with the
// label (tag nixda:image). It returns the AMI ID. When an AMI of the same image exists, it returns that AMI.
func (im *Images) Upload(ctx context.Context, dir, label string) (string, error) {
	dir = filepath.Clean(dir)
	b, err := os.ReadFile(filepath.Join(dir, "nix-support", "image-info.json"))
	if err != nil {
		return "", fmt.Errorf("%s is not an image of packages.worker-image-aws: %w", dir, err)
	}
	var info imageInfo
	if err := json.Unmarshal(b, &info); err != nil {
		return "", fmt.Errorf("image-info.json: %w", err)
	}
	arch := map[string]types.ArchitectureValues{"x86_64-linux": types.ArchitectureValuesX8664,
		"aarch64-linux": types.ArchitectureValuesArm64}[info.System]
	if arch == "" {
		return "", fmt.Errorf("image-info.json: unknown system %q", info.System)
	}
	mode := types.BootModeValues(info.BootMode)
	if mode != types.BootModeValuesUefi && mode != types.BootModeValuesLegacyBios {
		return "", fmt.Errorf("image-info.json: unknown boot mode %q", info.BootMode)
	}

	out, err := im.EC2.DescribeImages(ctx, im.ownFilter(types.Filter{Name: aws.String("tag:" + TagSource),
		Values: []string{dir}}))
	if err != nil {
		return "", classify("describe images", err)
	}
	for _, i := range out.Images {
		if i.State == types.ImageStateAvailable || i.State == types.ImageStatePending {
			im.log().Info("the image is already uploaded", "ami", aws.ToString(i.ImageId), "source", dir)
			return aws.ToString(i.ImageId), nil
		}
	}

	t := []string{TagCoordinator, im.Coordinator, TagImage, label, TagSource, dir, "Name", "nixda-" + label}
	snap, err := im.uploadSnapshot(ctx, info.File, tags(t...))
	if snap == "" {
		return "", err
	}
	ok := false
	defer func() {
		if !ok { // the snapshot without an AMI costs money: delete it
			if _, derr := im.EC2.DeleteSnapshot(context.WithoutCancel(ctx),
				&ec2.DeleteSnapshotInput{SnapshotId: aws.String(snap)}); derr != nil {
				im.log().Error("delete the snapshot", "snapshot", snap, "err", derr)
			}
		}
	}()
	if err != nil {
		return "", err
	}
	if err := im.waitSnapshot(ctx, snap); err != nil {
		return "", err
	}
	name := fmt.Sprintf("nixda-%s-%s-%d", im.Coordinator, label, im.now().Unix())
	r, err := im.EC2.RegisterImage(ctx, &ec2.RegisterImageInput{
		Name:               aws.String(name),
		Description:        aws.String("nixda worker " + filepath.Base(dir)),
		Architecture:       arch,
		BootMode:           mode,
		EnaSupport:         aws.Bool(true),
		ImdsSupport:        types.ImdsSupportValuesV20,
		VirtualizationType: aws.String("hvm"),
		RootDeviceName:     aws.String("/dev/xvda"),
		BlockDeviceMappings: []types.BlockDeviceMapping{{DeviceName: aws.String("/dev/xvda"),
			Ebs: &types.EbsBlockDevice{SnapshotId: aws.String(snap), VolumeType: types.VolumeTypeGp3,
				DeleteOnTermination: aws.Bool(true)}}},
		TagSpecifications: []types.TagSpecification{{ResourceType: types.ResourceTypeImage, Tags: tags(t...)}},
	})
	if err != nil {
		return "", classify("register image", err)
	}
	ok = true
	ami := aws.ToString(r.ImageId)
	im.log().Info("image registered", "ami", ami, "name", name, "snapshot", snap)
	return ami, nil
}

// uploadSnapshot writes the file into a new snapshot (blocks of zeros are not sent; S-2). It returns the snapshot ID
// also with an error after the start, so that the caller can delete it.
func (im *Images) uploadSnapshot(ctx context.Context, path string, t []types.Tag) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	const gib = 1 << 30
	var et []ebstypes.Tag
	for _, x := range t {
		et = append(et, ebstypes.Tag{Key: x.Key, Value: x.Value})
	}
	start := im.now()
	s, err := im.EBS.StartSnapshot(ctx, &ebs.StartSnapshotInput{
		VolumeSize:  aws.Int64((st.Size() + gib - 1) / gib),
		Description: aws.String("nixda worker image"),
		Timeout:     aws.Int32(60), // minutes: an unfinished snapshot goes to "error"
		Tags:        et,
	})
	if err != nil {
		return "", classify("start snapshot", err)
	}
	id := aws.ToString(s.SnapshotId)
	im.log().Info("snapshot started", "snapshot", id, "bytes", st.Size())

	type block struct {
		index int32
		data  []byte
	}
	parallel := im.Parallel
	if parallel <= 0 {
		parallel = 32
	}
	blocks := make(chan block, parallel)
	var sent atomic.Int32
	var once sync.Once
	var putErr error
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for range parallel {
		wg.Go(func() {
			for b := range blocks {
				if pctx.Err() != nil {
					continue
				}
				sum := sha256.Sum256(b.data)
				_, err := im.EBS.PutSnapshotBlock(pctx, &ebs.PutSnapshotBlockInput{
					SnapshotId:        aws.String(id),
					BlockIndex:        aws.Int32(b.index),
					BlockData:         bytes.NewReader(b.data),
					DataLength:        aws.Int32(int32(len(b.data))),
					Checksum:          aws.String(base64.StdEncoding.EncodeToString(sum[:])),
					ChecksumAlgorithm: ebstypes.ChecksumAlgorithmChecksumAlgorithmSha256,
				})
				if err != nil {
					once.Do(func() { putErr = fmt.Errorf("put block %d: %w", b.index, err); cancel() })
					continue
				}
				sent.Add(1)
			}
		})
	}
	zero := make([]byte, blockSize)
	var index int32
	var readErr error
	for pctx.Err() == nil {
		buf := make([]byte, blockSize)
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			if !bytes.Equal(buf, zero) { // the last block is padded with zeros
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
	if err := errors.Join(readErr, putErr, ctx.Err()); err != nil {
		return id, err
	}
	if _, err := im.EBS.CompleteSnapshot(ctx, &ebs.CompleteSnapshotInput{SnapshotId: aws.String(id),
		ChangedBlocksCount: aws.Int32(sent.Load())}); err != nil {
		return id, classify("complete snapshot", err)
	}
	im.log().Info("snapshot uploaded", "snapshot", id, "blocks", sent.Load(), "zeroBlocks", index-sent.Load(),
		"time", im.now().Sub(start).Round(time.Second))
	return id, nil
}

// waitSnapshot waits until the snapshot is completed (RegisterImage needs it; a maximum of 30 minutes).
func (im *Images) waitSnapshot(ctx context.Context, id string) error {
	deadline := im.now().Add(30 * time.Minute)
	for {
		out, err := im.EC2.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{id}})
		if err != nil {
			return classify("describe snapshot", err)
		}
		if len(out.Snapshots) == 1 {
			switch s := out.Snapshots[0]; s.State {
			case types.SnapshotStateCompleted:
				return nil
			case types.SnapshotStateError:
				return fmt.Errorf("snapshot %s: error: %s", id, aws.ToString(s.StateMessage))
			}
		}
		if !im.now().Before(deadline) {
			return fmt.Errorf("snapshot %s is not completed after 30 minutes", id)
		}
		if err := im.sleep(ctx, 5*time.Second); err != nil {
			return err
		}
	}
}

// List returns the AMIs of the coordinator, the newest first, with the pools that use them.
func (im *Images) List(ctx context.Context, pools []config.Pool) ([]Image, error) {
	out, err := im.EC2.DescribeImages(ctx, im.ownFilter())
	if err != nil {
		return nil, classify("describe images", err)
	}
	var l []Image
	for _, i := range out.Images {
		x := Image{ID: aws.ToString(i.ImageId), Name: aws.ToString(i.Name)}
		x.Created, _ = time.Parse(time.RFC3339, aws.ToString(i.CreationDate))
		for _, t := range i.Tags {
			switch aws.ToString(t.Key) {
			case TagImage:
				x.Label = aws.ToString(t.Value)
			case TagSource:
				x.Source = aws.ToString(t.Value)
			}
		}
		for _, m := range i.BlockDeviceMappings {
			if m.Ebs != nil && m.Ebs.SnapshotId != nil {
				x.Snapshots = append(x.Snapshots, aws.ToString(m.Ebs.SnapshotId))
			}
		}
		l = append(l, x)
	}
	slices.SortFunc(l, func(a, b Image) int { return b.Created.Compare(a.Created) })
	newest := map[string]bool{} // labels with the newest image found
	for k := range l {
		x := &l[k]
		for _, p := range pools {
			if p.Provider != "aws" {
				continue
			}
			if p.ImageID == x.ID || (p.ImageTag != "" && p.ImageTag == x.Label && !newest[x.Label]) {
				x.UsedBy = append(x.UsedBy, p.Name)
			}
		}
		if x.Label != "" {
			newest[x.Label] = true
		}
	}
	return l, nil
}

// Prune deletes the AMIs (and their snapshots) of the coordinator that no pool uses and that are older than minAge.
// With dryRun, it only returns them.
func (im *Images) Prune(ctx context.Context, pools []config.Pool, minAge time.Duration, dryRun bool) ([]Image,
	error) {
	l, err := im.List(ctx, pools)
	if err != nil {
		return nil, err
	}
	var del []Image
	for _, x := range l {
		if len(x.UsedBy) > 0 || x.Created.IsZero() || im.now().Sub(x.Created) < minAge {
			continue
		}
		del = append(del, x)
		if dryRun {
			continue
		}
		if _, err := im.EC2.DeregisterImage(ctx, &ec2.DeregisterImageInput{ImageId: aws.String(x.ID)}); err != nil {
			return del, classify("deregister "+x.ID, err)
		}
		for _, s := range x.Snapshots {
			if _, err := im.EC2.DeleteSnapshot(ctx, &ec2.DeleteSnapshotInput{SnapshotId: aws.String(s)}); err != nil {
				return del, classify("delete snapshot "+s, err)
			}
		}
		im.log().Info("image deleted", "ami", x.ID, "label", x.Label, "snapshots", x.Snapshots)
	}
	return del, nil
}

// FormatAge is the age of an image for the list ("3d", "5h").
func FormatAge(d time.Duration) string {
	if d >= 48*time.Hour {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return d.Round(time.Minute).String()
}
