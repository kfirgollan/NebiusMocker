package dal

import (
	"testing"
	"time"

	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/compute/domain"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsRecords(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	instances := NewInstanceRepo(st)
	disks := NewDiskRepo(st)
	snaps := NewSnapshotRepo(st)
	images := NewImageRepo(st)
	fss := NewFilesystemRepo(st)
	gpus := NewGpuClusterRepo(st)
	nvls := NewNVLInstanceGroupRepo(st)
	nodes := NewNodeRepo(st)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, p := range []string{"project-a", "project-b"} {
		inst := instance("computeinstance-"+p, "i")
		inst.Metadata.ParentId = p
		err := instances.Txn(ctx, func(tx domain.InstanceTx) error {
			if err := tx.CreateInstance(inst); err != nil {
				return err
			}
			return tx.SetStoppedAt(inst.GetMetadata().GetId(), now)
		})
		if err != nil {
			t.Fatal(err)
		}
		// The node group may already be purged: the record hangs under it.
		if err := nodes.Put(ctx, domain.NodeRecord{InstanceID: inst.GetMetadata().GetId(), NodeGroupID: "ng-" + p, Name: "n", ClusterID: "c"}); err != nil {
			t.Fatal(err)
		}
		d := disk("computedisk-"+p, "d")
		d.Metadata.ParentId = p
		sn := snapshot("computedisksnapshot-"+p, "s", d.GetMetadata().GetId())
		sn.Metadata.ParentId = p
		img := image("computeimage-"+p, "img")
		img.Metadata.ParentId = p
		fs := filesystem("computefilesystem-"+p, "fs")
		fs.Metadata.ParentId = p
		gc := gpuCluster("computegpucluster-"+p, "g")
		gc.Metadata.ParentId = p
		nv := nvlGroup("computenvlinstancegroup-"+p, "g")
		nv.Metadata.ParentId = p
		for _, create := range []func() error{
			func() error { return disks.Create(ctx, d) },
			func() error { return snaps.Create(ctx, sn) },
			func() error { return images.Create(ctx, img) },
			func() error { return fss.Create(ctx, fs) },
			func() error {
				return fss.Expose(ctx, fs.GetMetadata().GetId(), "storagebucket-"+p, func(*computepb.Filesystem) error { return nil })
			},
			func() error { return gpus.Create(ctx, gc) },
			func() error { return nvls.Create(ctx, nv) },
			func() error { return NewInstanceOpIndex(st).Add(ctx, p, "op-i-"+p) },
			func() error { return NewDiskOpIndex(st).Add(ctx, p, "op-d-"+p) },
			func() error { return NewOpIndex(st).Add(ctx, p, "op-img-"+p) },
			func() error { return NewFilesystemOpIndex(st).Add(ctx, p, "op-f-"+p) },
			func() error { return NewGpuClusterOpIndex(st).Add(ctx, p, "op-g-"+p) },
		} {
			if err := create(); err != nil {
				t.Fatal(err)
			}
		}
	}

	for range 2 { // a retried purge succeeds
		if err := PurgeParents(ctx, st, []string{"project-a"}); err != nil {
			t.Fatalf("PurgeParents: %v", err)
		}
	}

	err := st.View(ctx, func(tx store.Tx) error {
		left, err := store.Subtree(tx, "project-a")
		if err != nil {
			return err
		}
		if len(left) != 0 {
			t.Errorf("project-a leftovers: %v", left)
		}
		for _, k := range []string{kindNode, kindInstanceStopped} {
			if _, err := tx.Get(k, "computeinstance-project-a"); err == nil {
				t.Errorf("%s record of project-a survived", k)
			}
			if _, err := tx.Get(k, "computeinstance-project-b"); err != nil {
				t.Errorf("%s record of project-b: %v", k, err)
			}
		}
		kept, err := store.Subtree(tx, "project-b")
		if err != nil {
			return err
		}
		if len(kept) != 13 { // 7 resources + exposure + 5 op-index entries
			t.Errorf("project-b has %d records, want 13: %v", len(kept), kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
