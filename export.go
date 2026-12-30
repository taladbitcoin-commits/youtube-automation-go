package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ExportManifestEntry struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type ExportManifest struct {
	ProjectID   string                `json:"project_id"`
	Title       string                `json:"title"`
	GeneratedAt string                `json:"generated_at"`
	Version     string                `json:"version"`
	Files       []ExportManifestEntry `json:"files"`
}

func buildSocialCopy(p Project) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Social Copy — %s\n\n", p.Title)
	fmt.Fprintf(&b, "## YouTube\n**Title:** %s\n\n%s\n\n", p.Title, p.Description)
	fmt.Fprintf(&b, "## Facebook / Reels\n%s\n\n#ReviewIT #Tech #Automation\n\n", p.Idea)
	fmt.Fprintf(&b, "## TikTok / Shorts\n%s\n\n", p.Title)
	for i, sc := range p.Scenes {
		if strings.TrimSpace(sc.Narration) != "" {
			fmt.Fprintf(&b, "- **Scene %d (%ds):** %s\n", i+1, sc.Duration, sc.Narration)
		}
	}
	return b.String()
}

func addFileToZip(zw *zip.Writer, zipName, diskPath string) (ExportManifestEntry, error) {
	f, err := os.Open(diskPath)
	if err != nil {
		return ExportManifestEntry{}, err
	}
	defer f.Close()

	w, err := zw.Create(zipName)
	if err != nil {
		return ExportManifestEntry{}, err
	}

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), f)
	if err != nil {
		return ExportManifestEntry{}, err
	}

	return ExportManifestEntry{
		Name:   zipName,
		Bytes:  n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

func addBytesToZip(zw *zip.Writer, zipName string, data []byte) (ExportManifestEntry, error) {
	w, err := zw.Create(zipName)
	if err != nil {
		return ExportManifestEntry{}, err
	}
	if _, err := w.Write(data); err != nil {
		return ExportManifestEntry{}, err
	}
	sum := sha256.Sum256(data)
	return ExportManifestEntry{
		Name:   zipName,
		Bytes:  int64(len(data)),
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

// writeReviewZip streams a complete Review ZIP pack to w (HTTP response or local file).
func writeReviewZip(w io.Writer, p Project) (ExportManifest, error) {
	zw := zip.NewWriter(w)
	defer zw.Close()

	manifest := ExportManifest{
		ProjectID:   p.ID,
		Title:       p.Title,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Version:     "go-v1.1.0",
		Files:       []ExportManifestEntry{},
	}

	// 1. Main rendered video
	if p.Final != "" {
		if entry, err := addFileToZip(zw, "video_16x9.mp4", p.Final); err == nil {
			manifest.Files = append(manifest.Files, entry)
		}
	}

	// 2. Subtitles (.srt)
	if p.SRTFile != "" {
		if entry, err := addFileToZip(zw, "subtitles/final.srt", p.SRTFile); err == nil {
			manifest.Files = append(manifest.Files, entry)
		}
	}

	// 3. Thumbnails & individual scene clips
	for i, sc := range p.Scenes {
		if sc.Thumb != "" {
			name := fmt.Sprintf("thumbnails/scene_%02d.jpg", i+1)
			if entry, err := addFileToZip(zw, name, sc.Thumb); err == nil {
				manifest.Files = append(manifest.Files, entry)
			}
		}
	}

	// 4. metadata.json
	metaBytes, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return manifest, err
	}
	if entry, err := addBytesToZip(zw, "metadata.json", metaBytes); err != nil {
		return manifest, err
	} else {
		manifest.Files = append(manifest.Files, entry)
	}

	// 5. social_copy.md
	copyBytes := []byte(buildSocialCopy(p))
	if entry, err := addBytesToZip(zw, "social_copy.md", copyBytes); err != nil {
		return manifest, err
	} else {
		manifest.Files = append(manifest.Files, entry)
	}

	// 6. manifest.json (with SHA-256 checksums for all previous entries)
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return manifest, err
	}
	if _, err := addBytesToZip(zw, "manifest.json", manifestBytes); err != nil {
		return manifest, err
	}

	if err := zw.Close(); err != nil {
		return manifest, err
	}
	return manifest, nil
}

// exportReviewZipToFile writes review_{pid}.zip to disk (used by MCP tool).
func exportReviewZipToFile(outDir string, p Project) (string, ExportManifest, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", ExportManifest{}, err
	}
	zipPath := filepath.Join(outDir, fmt.Sprintf("review_%s.zip", p.ID))
	f, err := os.Create(zipPath)
	if err != nil {
		return "", ExportManifest{}, err
	}
	defer f.Close()

	manifest, err := writeReviewZip(f, p)
	if err != nil {
		return "", ExportManifest{}, err
	}
	return zipPath, manifest, nil
}

// RegisterExportRoute attaches GET /api/project/{pid}/export to the mux.
func RegisterExportRoute(mux *http.ServeMux, st *Studio) {
	mux.HandleFunc("GET /api/project/{pid}/export", func(w http.ResponseWriter, r *http.Request) {
		p, err := st.Get(r.PathValue("pid"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		filename := fmt.Sprintf("review_%s.zip", p.ID)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		if _, err := writeReviewZip(w, p); err != nil {
			// Headers already sent during streaming; log to stderr so JSON isn't corrupted.
			fmt.Fprintf(os.Stderr, "export zip error (%s): %v\n", p.ID, err)
		}
	})
}
