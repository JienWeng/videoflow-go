package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"videoflow-go/internal/models"
)

func pngBytesColor(c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestReplaceAssetFileUpdatesInPlaceAndClearsSelfCheck(t *testing.T) {
	s, _ := bareServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("replace-file must not call external services: %s", r.URL.Path)
	})
	project, _ := s.database.GetActiveProjectID()

	oldPath := writePicture(t, s, "tree-orig", 16, 16, 20)
	asset := &models.Asset{
		ProjectID:    &project,
		Type:         "location",
		Name:         "Big Tree",
		Description:  "A sunny park oak",
		FilePath:     oldPath,
		TagsJSON:     json.RawMessage(`["park"]`),
		MetadataJSON: json.RawMessage(`{"consistency_review":"rejected","locked_traits":{"bark":"warm brown"},"self_check":{"kind":"scene_picture","result":{"verdict":"fix","score":60}}}`),
	}
	if err := s.database.CreateAsset(asset); err != nil {
		t.Fatal(err)
	}
	assetList, _ := json.Marshal([]string{asset.ID})
	scene := &models.Scene{
		ProjectID:    &project,
		Title:        "Under the Tree",
		Summary:      "Kids arrive by the big oak",
		Duration:     4,
		AspectRatio:  "9:16",
		AssetIDsJSON: assetList,
		SceneJSON:    json.RawMessage(`{"selected_asset_ids":["` + asset.ID + `"]}`),
	}
	if err := s.database.CreateScene(scene); err != nil {
		t.Fatal(err)
	}

	// Non-image upload is rejected without touching the existing asset.
	var badBuf bytes.Buffer
	badForm := multipart.NewWriter(&badBuf)
	part, _ := badForm.CreateFormFile("file", "notes.txt")
	_, _ = part.Write([]byte("not an image"))
	badForm.Close()
	badReq := httptest.NewRequest("POST", "/assets/"+asset.ID+"/replace-file", &badBuf)
	badReq.Header.Set("Content-Type", badForm.FormDataContentType())
	badW := httptest.NewRecorder()
	s.Router().ServeHTTP(badW, badReq)
	if badW.Code != 400 {
		t.Fatalf("expected 400 for non-image upload, got %d %s", badW.Code, badW.Body.String())
	}

	// Valid replacement PNG updates file_path in place, marks uploaded:true, and keeps scene link.
	newPNG := pngBytesColor(color.RGBA{10, 200, 90, 255})
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	imgPart, _ := form.CreateFormFile("file", "new-tree.png")
	_, _ = imgPart.Write(newPNG)
	form.Close()
	req := httptest.NewRequest("POST", "/assets/"+asset.ID+"/replace-file", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200 on replace-file, got %d %s", w.Code, w.Body.String())
	}
	var updated models.Asset
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID != asset.ID || updated.FilePath == oldPath || !strings.HasPrefix(updated.FilePath, "storage/assets/"+asset.ID+"-") {
		t.Fatalf("unexpected replaced asset: id=%s path=%s old=%s", updated.ID, updated.FilePath, oldPath)
	}
	full, _ := s.storagePath(updated.FilePath)
	gotBytes, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(gotBytes, newPNG) {
		t.Fatalf("saved file bytes mismatch: err=%v len=%d", err, len(gotBytes))
	}
	if storedSelfCheck(updated.MetadataJSON) != nil {
		t.Fatalf("expected stale self_check to be cleared: %s", updated.MetadataJSON)
	}
	if !isUploadedAsset(updated.MetadataJSON) || !models.ReferenceApproved(updated.MetadataJSON) {
		t.Fatalf("expected uploaded:true and approved metadata, got %s", updated.MetadataJSON)
	}
	if !strings.Contains(string(updated.MetadataJSON), `"warm brown"`) {
		t.Fatalf("expected locked_traits preserved, got %s", updated.MetadataJSON)
	}
	savedScene, _ := s.database.GetScene(scene.ID)
	if !strings.Contains(string(savedScene.AssetIDsJSON), asset.ID) {
		t.Fatalf("scene link broken after replace: %s", savedScene.AssetIDsJSON)
	}
}

func TestTweakAssetUpdatesImageInPlace(t *testing.T) {
	tweakedPNG := pngBytesColor(color.RGBA{240, 180, 40, 255})
	tweakedB64 := base64.StdEncoding.EncodeToString(tweakedPNG)
	var seenImageReq map[string]any

	s := routerServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"openai/gpt-4o-mini","architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}}]}`)
		case "/images/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"openai/gpt-image-2","supported_parameters":{"aspect_ratio":{"type":"enum","values":["1:1","16:9","9:16","4:3","3:4"]},"input_references":{"type":"array"}}}]}`)
		case "/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"prompt":"Edited warm golden light on oak"}`}}}})
		case "/images":
			_ = json.NewDecoder(r.Body).Decode(&seenImageReq)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": tweakedB64, "media_type": "image/png"}}})
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
	})
	project, _ := s.database.GetActiveProjectID()
	oldPath := writePicture(t, s, "tree-before", 32, 32, 40)
	asset := &models.Asset{
		ProjectID:    &project,
		Type:         "location",
		Name:         "Big Tree",
		Description:  "Sunny park oak",
		FilePath:     oldPath,
		TagsJSON:     json.RawMessage(`[]`),
		MetadataJSON: json.RawMessage(`{"locked_traits":{"bark":"smooth"},"self_check":{"kind":"scene_picture","result":{"verdict":"fix","score":65}}}`),
	}
	if err := s.database.CreateAsset(asset); err != nil {
		t.Fatal(err)
	}

	w := call(t, s, "POST", "/assets/"+asset.ID+"/tweak", `{"instruction":"add golden sunset light"}`)
	if w.Code != 200 {
		t.Fatalf("expected 200 from tweak, got %d %s", w.Code, w.Body.String())
	}
	var updated models.Asset
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID != asset.ID || updated.FilePath == oldPath {
		t.Fatalf("expected in-place update on same asset id %s, got id=%s path=%s", asset.ID, updated.ID, updated.FilePath)
	}
	refs, _ := seenImageReq["input_references"].([]any)
	if len(refs) == 0 {
		t.Fatalf("expected Reference Image 1 sent to image generator, got %+v", seenImageReq)
	}
	full, _ := s.storagePath(updated.FilePath)
	gotBytes, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(gotBytes, tweakedPNG) {
		t.Fatalf("tweaked file bytes mismatch: err=%v len=%d", err, len(gotBytes))
	}
	metaStr := string(updated.MetadataJSON)
	if !strings.Contains(metaStr, `"add golden sunset light"`) || !strings.Contains(metaStr, `"smooth"`) || storedSelfCheck(updated.MetadataJSON) != nil {
		t.Fatalf("unexpected tweaked metadata: %s", metaStr)
	}
	list, err := s.database.ListAssets(project)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected temporary asset row cleaned up leaving 1 asset, got len=%d err=%v", len(list), err)
	}
}
