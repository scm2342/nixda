package aws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ebs"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/scm2342/nixda/internal/config"
)

type fakeImages struct {
	mu        sync.Mutex
	blocks    map[int32]int // index → length
	completed int32
	startTags map[string]string
	snapState []types.SnapshotState // the states of DescribeSnapshots, one for each call
	images    []types.Image
	register  *ec2.RegisterImageInput
	regErr    error
	putErr    error
	deleted   []string // snapshots
	dereg     []string
}

func (f *fakeImages) StartSnapshot(_ context.Context, in *ebs.StartSnapshotInput, _ ...func(*ebs.Options)) (
	*ebs.StartSnapshotOutput, error) {
	f.startTags = map[string]string{}
	for _, t := range in.Tags {
		f.startTags[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return &ebs.StartSnapshotOutput{SnapshotId: aws.String("snap-1")}, nil
}

func (f *fakeImages) PutSnapshotBlock(_ context.Context, in *ebs.PutSnapshotBlockInput, _ ...func(*ebs.Options)) (
	*ebs.PutSnapshotBlockOutput, error) {
	b, _ := io.ReadAll(in.BlockData)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return nil, f.putErr
	}
	f.blocks[aws.ToInt32(in.BlockIndex)] = len(b)
	return &ebs.PutSnapshotBlockOutput{}, nil
}

func (f *fakeImages) CompleteSnapshot(_ context.Context, in *ebs.CompleteSnapshotInput, _ ...func(*ebs.Options)) (
	*ebs.CompleteSnapshotOutput, error) {
	f.completed = aws.ToInt32(in.ChangedBlocksCount)
	return &ebs.CompleteSnapshotOutput{}, nil
}

func (f *fakeImages) DescribeImages(_ context.Context, in *ec2.DescribeImagesInput, _ ...func(*ec2.Options)) (
	*ec2.DescribeImagesOutput, error) {
	var out []types.Image
	for _, i := range f.images {
		ok := true
		for _, fl := range in.Filters {
			key := strings.TrimPrefix(aws.ToString(fl.Name), "tag:")
			found := false
			for _, t := range i.Tags {
				if aws.ToString(t.Key) == key && aws.ToString(t.Value) == fl.Values[0] {
					found = true
				}
			}
			ok = ok && found
		}
		if ok {
			out = append(out, i)
		}
	}
	return &ec2.DescribeImagesOutput{Images: out}, nil
}

func (f *fakeImages) DescribeSnapshots(context.Context, *ec2.DescribeSnapshotsInput, ...func(*ec2.Options)) (
	*ec2.DescribeSnapshotsOutput, error) {
	s := f.snapState[0]
	if len(f.snapState) > 1 {
		f.snapState = f.snapState[1:]
	}
	return &ec2.DescribeSnapshotsOutput{Snapshots: []types.Snapshot{{SnapshotId: aws.String("snap-1"), State: s}}}, nil
}

func (f *fakeImages) RegisterImage(_ context.Context, in *ec2.RegisterImageInput, _ ...func(*ec2.Options)) (
	*ec2.RegisterImageOutput, error) {
	if f.regErr != nil {
		return nil, f.regErr
	}
	f.register = in
	return &ec2.RegisterImageOutput{ImageId: aws.String("ami-1")}, nil
}

func (f *fakeImages) DeregisterImage(_ context.Context, in *ec2.DeregisterImageInput, _ ...func(*ec2.Options)) (
	*ec2.DeregisterImageOutput, error) {
	f.dereg = append(f.dereg, aws.ToString(in.ImageId))
	return &ec2.DeregisterImageOutput{}, nil
}

func (f *fakeImages) DeleteSnapshot(_ context.Context, in *ec2.DeleteSnapshotInput, _ ...func(*ec2.Options)) (
	*ec2.DeleteSnapshotOutput, error) {
	f.deleted = append(f.deleted, aws.ToString(in.SnapshotId))
	return &ec2.DeleteSnapshotOutput{}, nil
}

// imageDir makes an image like packages.worker-image-aws: 5 blocks, two of them zeros, the last one short.
func imageDir(t *testing.T) string {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "nix-support"), 0o755); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "disk.img")
	data := make([]byte, 4*blockSize+1000)
	data[0], data[3*blockSize+5], data[4*blockSize+999] = 1, 2, 3
	if err := os.WriteFile(img, data, 0o644); err != nil {
		t.Fatal(err)
	}
	info, _ := json.Marshal(map[string]string{"boot_mode": "uefi", "system": "x86_64-linux", "file": img})
	if err := os.WriteFile(filepath.Join(dir, "nix-support", "image-info.json"), info, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newImages(f *fakeImages) *Images {
	return &Images{EBS: f, EC2: f, Coordinator: "test", Log: slog.New(slog.DiscardHandler), Parallel: 3,
		Sleep: func(context.Context, time.Duration) error { return nil }, Now: func() time.Time { return t0 }}
}

func TestUpload(t *testing.T) {
	f := &fakeImages{blocks: map[int32]int{}, snapState: []types.SnapshotState{types.SnapshotStatePending,
		types.SnapshotStateCompleted}}
	dir := imageDir(t)
	ami, err := newImages(f).Upload(context.Background(), dir, "worker")
	if err != nil || ami != "ami-1" {
		t.Fatalf("%s %v", ami, err)
	}
	if len(f.blocks) != 3 || f.blocks[0] != blockSize || f.blocks[3] != blockSize || f.blocks[4] != blockSize ||
		f.completed != 3 {
		t.Fatalf("blocks %v completed %d: blocks of zeros are not sent, the last block is padded", f.blocks,
			f.completed)
	}
	if f.startTags[TagCoordinator] != "test" || f.startTags[TagImage] != "worker" || f.startTags[TagSource] != dir {
		t.Fatalf("snapshot tags %v", f.startTags)
	}
	r := f.register
	if r.BootMode != types.BootModeValuesUefi || r.Architecture != types.ArchitectureValuesX8664 ||
		r.ImdsSupport != types.ImdsSupportValuesV20 || !aws.ToBool(r.EnaSupport) ||
		aws.ToString(r.BlockDeviceMappings[0].Ebs.SnapshotId) != "snap-1" ||
		aws.ToString(r.Name) != "nixda-test-worker-"+itoa(t0.Unix()) {
		t.Fatalf("register %+v", r)
	}
	if len(f.deleted) != 0 {
		t.Fatalf("the snapshot of the AMI was deleted: %v", f.deleted)
	}

	// The same image again: the existing AMI, no upload.
	f.images = []types.Image{{ImageId: aws.String("ami-1"), State: types.ImageStateAvailable,
		Tags: tags(TagCoordinator, "test", TagSource, dir)}}
	f.register, f.blocks = nil, map[int32]int{}
	ami, err = newImages(f).Upload(context.Background(), dir, "worker")
	if err != nil || ami != "ami-1" || f.register != nil || len(f.blocks) != 0 {
		t.Fatalf("second upload: %s %v %v", ami, err, f.blocks)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestUploadErrorsDeleteTheSnapshot(t *testing.T) {
	for name, set := range map[string]func(*fakeImages){
		"put":      func(f *fakeImages) { f.putErr = errors.New("network") },
		"snapshot": func(f *fakeImages) { f.snapState = []types.SnapshotState{types.SnapshotStateError} },
		"register": func(f *fakeImages) { f.regErr = apiErr("UnauthorizedOperation") },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeImages{blocks: map[int32]int{}, snapState: []types.SnapshotState{types.SnapshotStateCompleted}}
			set(f)
			if _, err := newImages(f).Upload(context.Background(), imageDir(t), "worker"); err == nil {
				t.Fatal("no error")
			}
			if len(f.deleted) != 1 || f.deleted[0] != "snap-1" {
				t.Fatalf("deleted %v", f.deleted)
			}
		})
	}
	if _, err := newImages(&fakeImages{}).Upload(context.Background(), t.TempDir(), "worker"); err == nil ||
		!strings.Contains(err.Error(), "not an image") {
		t.Fatalf("a directory without image-info.json: %v", err)
	}
}

func TestListAndPrune(t *testing.T) {
	img := func(id, label, created string) types.Image {
		return types.Image{ImageId: aws.String(id), CreationDate: aws.String(created),
			Tags: tags(TagCoordinator, "test", TagImage, label),
			BlockDeviceMappings: []types.BlockDeviceMapping{{Ebs: &types.EbsBlockDevice{
				SnapshotId: aws.String("snap-" + id)}}}}
	}
	f := &fakeImages{images: []types.Image{
		img("ami-old", "worker", "2026-11-01T00:00:00Z"),   // old, not the newest worker: deleted
		img("ami-new", "worker", "2026-12-10T00:00:00Z"),   // the newest worker: used by pool kvm
		img("ami-fixed", "other", "2026-10-01T00:00:00Z"),  // used by imageId
		img("ami-recent", "other", "2026-12-09T00:00:00Z"), // not used, but younger than 7 days
	}}
	pools := []config.Pool{{Name: "kvm", Provider: "aws", ImageTag: "worker"},
		{Name: "pinned", Provider: "aws", ImageID: "ami-fixed"}}
	im := newImages(f)
	l, err := im.List(context.Background(), pools)
	if err != nil || len(l) != 4 || l[0].ID != "ami-new" || strings.Join(l[0].UsedBy, ",") != "kvm" {
		t.Fatalf("list %+v %v", l, err)
	}
	del, err := im.Prune(context.Background(), pools, 7*24*time.Hour, true)
	if err != nil || len(del) != 1 || del[0].ID != "ami-old" || len(f.dereg) != 0 {
		t.Fatalf("dry run %+v %v %v", del, err, f.dereg)
	}
	if _, err := im.Prune(context.Background(), pools, 7*24*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.dereg, ",") != "ami-old" || strings.Join(f.deleted, ",") != "snap-ami-old" {
		t.Fatalf("deregistered %v, deleted %v", f.dereg, f.deleted)
	}
}
