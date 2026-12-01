package db_test

import (
	"path/filepath"
	"sync"
	"testing"

	"videoflow-go/internal/db"
	"videoflow-go/internal/models"
)

func TestFileDBReadPoolConcurrentReadWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.sqlite")
	database, err := db.Open(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()

	projectID, err := database.GetActiveProjectID()
	if err != nil {
		t.Fatalf("active project: %v", err)
	}

	const writers = 1
	const readers = 6
	const iters = 30

	var wg sync.WaitGroup
	errs := make(chan error, (writers+readers)*iters)

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				if _, err := database.ListRenderJobs(projectID); err != nil {
					errs <- err
					return
				}
				if _, err := database.ListProjectShots(projectID); err != nil {
					errs <- err
					return
				}
			}
		}()
	}

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				s := &models.Scene{ProjectID: &projectID, Title: "Scene", Summary: "Sum", Duration: 5, AspectRatio: "16:9"}
				if err := database.CreateScene(s); err != nil {
					errs <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read/write failed: %v", err)
	}

	j1 := &models.RenderJob{ProjectID: &projectID, Provider: "gemini", Model: "m", Status: models.StatusSucceeded}
	j2 := &models.RenderJob{ProjectID: &projectID, Provider: "gemini", Model: "m", Status: models.StatusSucceeded}
	if err := database.CreateRenderJobs([]*models.RenderJob{j1, j2}); err != nil {
		t.Fatalf("create jobs: %v", err)
	}
	o1 := &models.RenderOutput{RenderJobID: j1.ID, VideoPath: "storage/outputs/a.mp4", Selected: true}
	o2 := &models.RenderOutput{RenderJobID: j2.ID, VideoPath: "storage/outputs/b.mp4", Selected: false}
	if err := database.CreateRenderOutput(o1); err != nil {
		t.Fatalf("create o1: %v", err)
	}
	if err := database.CreateRenderOutput(o2); err != nil {
		t.Fatalf("create o2: %v", err)
	}
	batched, err := database.ListOutputsByJobIDs([]string{j1.ID, j2.ID})
	if err != nil {
		t.Fatalf("batch outputs: %v", err)
	}
	if len(batched[j1.ID]) != 1 || len(batched[j2.ID]) != 1 {
		t.Fatalf("unexpected batched outputs: %+v", batched)
	}
}
