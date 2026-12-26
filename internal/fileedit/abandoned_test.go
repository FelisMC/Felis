package fileedit

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSweepAfterAnEndedJobLosesNoFiles(t *testing.T) {
	root := t.TempDir()
	putTransferFile(t, root, "world/.felis-move-444444444444/new/moved.txt", "only copy")
	putTransferFile(t, root, "world/.felis-edit-111111111111", "partial")
	putTransferFile(t, root, "world/.felis-unzip-222222222222/new/running.txt", "running")
	res := exec(t, root, Request{Op: OpSweep, Abandoned: []string{"world/.felis-move-444444444444", "world/.felis-edit-111111111111"}})
	if res.Code != "" {
		t.Fatalf("sweep: %+v", res)
	}
	if res := exec(t, root, Request{Op: OpRead, Path: "world/move-recovery-444444444444/moved.txt"}); string(res.Content) != "only copy" {
		t.Fatalf("read the file of the ended move: %+v", res)
	}
	assertAbsent(t, filepath.Join(root, "world/.felis-edit-111111111111"))
	if got := mustRead(t, filepath.Join(root, "world/.felis-unzip-222222222222/new/running.txt")); got != "running" {
		t.Fatalf("a running operation's file holds %q", got)
	}
}

func TestOnlyEndedJobsAreAbandoned(t *testing.T) {
	failed := batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}
	cs := fake.NewSimpleClientset()
	p := opParams(OpUpload)
	p.Async = true
	for opID, status := range map[string]batchv1.JobStatus{
		"aaaaaaaaaaaa0001": {Conditions: []batchv1.JobCondition{failed}},
		"bbbbbbbbbbbb0002": {Active: 1},
		"cccccccccccc0003": {Conditions: []batchv1.JobCondition{failed}, Terminating: new(int32(1))},
	} {
		p.OpID, p.Path = opID, "plugins/"+opID+".jar"
		addJob(t, cs, p, status)
	}
	got, err := NewK8sRunner(cs).Abandoned(context.Background(), p.Namespace, p.Server)
	if err != nil || len(got) != 1 || got[0] != "plugins/.felis-edit-aaaaaaaaaaaa" {
		t.Fatalf("abandoned = %q, %v; want only the entry of the Job that ended", got, err)
	}
}

func TestEndedJobNamesTheStagingItsOperationUsed(t *testing.T) {
	const server, body = "survival", "jar"
	ctx := context.Background()
	for op, start := range map[string]func(*Editor) (OpState, error){
		OpUpload: func(e *Editor) (OpState, error) {
			src := UploadSource{URL: "http://internal", Token: "token", Size: int64(len(body)), SHA256: digest([]byte(body))}
			return e.StartUpload(ctx, server, "config/new.jar", src, false)
		},
		OpUnzip: func(e *Editor) (OpState, error) { return e.StartUnzip(ctx, server, "config/pack.zip", false) },
		OpZip: func(e *Editor) (OpState, error) {
			return e.StartZip(ctx, server, []string{"world"}, "config/world.zip", false)
		},
		OpCopy: func(e *Editor) (OpState, error) {
			return e.StartTransfer(ctx, server, OpCopy, []string{"world"}, "config", false)
		},
		OpMove: func(e *Editor) (OpState, error) {
			return e.StartTransfer(ctx, server, OpMove, []string{"world"}, "config", false)
		},
	} {
		t.Run(op, func(t *testing.T) {
			runner := &fakeRunner{}
			if _, err := start(&Editor{Runner: runner, Config: Config{Image: "img"}}); err != nil {
				t.Fatal(err)
			}
			p := runner.started[0]
			cs := fake.NewSimpleClientset()
			addJob(t, cs, p, batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}})
			names, err := NewK8sRunner(cs).Abandoned(ctx, p.Namespace, server)
			if err != nil || len(names) != 1 {
				t.Fatalf("abandoned = %q, %v", names, err)
			}

			root := t.TempDir()
			putTransferFile(t, root, "world/level.dat", "level")
			putTransferFile(t, root, "config/keep.txt", "keep")
			writeZip(t, filepath.Join(root, "config/pack.zip"), file("packed.txt", "packed"))
			used := false
			look := func() {
				if _, err := os.Lstat(filepath.Join(root, names[0])); err == nil {
					used = true
				}
			}
			oldRename := renameEntry
			defer func() { renameEntry = oldRename }()
			renameEntry = func(r *os.Root, from, to string) error {
				look()
				return oldRename(r, from, to)
			}
			res := exec(t, root, Request{
				Op: p.Op, Path: p.Path, To: p.To, Paths: p.Paths, OpID: p.OpID, Progress: func(int64, int64) { look() },
				Upload: (&fakeSource{body: body}).upload(int64(len(body)), digest([]byte(body))),
			})
			if res.Code != "" || !used {
				t.Fatalf("result %+v; %s in use = %v, want the operation to work there", res, names[0], used)
			}
		})
	}
}

// localRunner runs operations on a local folder; what runs in the cluster comes from the embedded runner.
type localRunner struct {
	*K8sRunner
	root string
}

func (l localRunner) Run(_ context.Context, p JobParams) ([]byte, error) {
	res, err := Execute(l.root, Request{Op: p.Op, Path: p.Path, Paths: p.Paths, OpID: p.OpID, Abandoned: p.Abandoned})
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func TestSweepAfterAScanFinishesOnlyEndedDeletions(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".felis-delete-aaaaaaaaaaaa/.keep", "world/.felis-delete-bbbbbbbbbbbb/r.0.0.mca", "world/.felis-delete-cccccccccccc/r.0.0.mca"} {
		putTransferFile(t, root, name, "deleted")
	}
	cs := fake.NewSimpleClientset()
	p := testParams(OpDelete)
	p.OpID = "bbbbbbbbbbbb0002"
	addJob(t, cs, p, batchv1.JobStatus{Active: 1})
	p.OpID = "cccccccccccc0003"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-without-job", Namespace: p.Namespace, Labels: filesLabels(p)},
		Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	if err := cs.Tracker().Add(pod); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	e := &Editor{Runner: localRunner{NewK8sRunner(cs), root}, Config: Config{Image: "img", Namespace: p.Namespace}}
	scan, err := e.DiskUsage(ctx, p.Server)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Sweep(ctx, p.Server, scan.Leftovers, scan.Deletions); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, filepath.Join(root, ".felis-delete-aaaaaaaaaaaa"))
	mustRead(t, filepath.Join(root, "world/.felis-delete-bbbbbbbbbbbb/r.0.0.mca"))
	mustRead(t, filepath.Join(root, "world/.felis-delete-cccccccccccc/r.0.0.mca"))
}

func addJob(t *testing.T, cs *fake.Clientset, p JobParams, status batchv1.JobStatus) {
	t.Helper()
	job, err := FilesJob(p)
	if err != nil {
		t.Fatal(err)
	}
	job.Status = status
	if err := cs.Tracker().Add(job); err != nil {
		t.Fatal(err)
	}
}
