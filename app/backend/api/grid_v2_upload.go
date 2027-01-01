package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/go-chi/chi/v5"

	"grid/internal/apphome"
	"grid/internal/gridv2"
	"grid/internal/validate"
)

const (
	// Allow multipart boundary/header overhead above the 50 MB file cap so an
	// exact 50 MB file is accepted while oversized bodies fail fast.
	gridV2UploadMultipartHeadroom = 64 * 1024
	gridV2UploadFormMemory        = 32 << 20 // 32 MiB before spilling to temp file
)

// POST /api/grid/tabs/{tabId}/upload
func (h *GridV2Handler) handleUploadTab(w http.ResponseWriter, r *http.Request) {
	sv, ok := h.requireService(w)
	if !ok {
		return
	}

	tabID := chi.URLParam(r, "tabId")
	if _, err := sv.ValidateTerminalTab(r.Context(), tabID); err != nil {
		writeGridV2Error(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, uploadMaxBytes+gridV2UploadMultipartHeadroom)

	if err := r.ParseMultipartForm(gridV2UploadFormMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeGridV2JSON(w, http.StatusRequestEntityTooLarge, gridv2.APIError{
				Code:  gridv2.ErrCodeInvalidRequest,
				Error: "File exceeds 50MB limit",
			})
			return
		}
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "Invalid multipart form",
		})
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, header, err := r.FormFile("file")
	if err != nil {
		writeGridV2JSON(w, http.StatusBadRequest, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "Missing file field",
		})
		return
	}
	defer func() { _ = file.Close() }()

	if header.Size > uploadMaxBytes {
		writeGridV2JSON(w, http.StatusRequestEntityTooLarge, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "File exceeds 50MB limit",
		})
		return
	}

	uploadsDir, err := apphome.UploadsDir()
	if err != nil {
		writeGridV2JSON(w, http.StatusInternalServerError, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: "Failed to resolve uploads directory",
		})
		return
	}
	cleanUploadsDir := filepath.Clean(uploadsDir)
	if err := os.MkdirAll(cleanUploadsDir, 0o700); err != nil {
		writeGridV2JSON(w, http.StatusInternalServerError, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: fmt.Sprintf("Failed to create uploads directory: %v", err),
		})
		return
	}
	if err := os.Chmod(cleanUploadsDir, 0o700); err != nil {
		writeGridV2JSON(w, http.StatusInternalServerError, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: fmt.Sprintf("Failed to set uploads directory permissions: %v", err),
		})
		return
	}

	now := time.Now()
	timestamp := fmt.Sprintf("%02d%02d%02d%02d%02d%02d",
		now.Year()%100, now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second())
	safeName := validate.SanitizeFilename(header.Filename)

	out, filePath, err := createUniqueUploadFile(cleanUploadsDir, timestamp, safeName)
	if err != nil {
		writeGridV2JSON(w, http.StatusInternalServerError, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: fmt.Sprintf("Failed to create upload file: %v", err),
		})
		return
	}

	written, copyErr := io.Copy(out, io.LimitReader(file, uploadMaxBytes+1))
	closeErr := out.Close()

	if copyErr != nil {
		_ = os.Remove(filePath)
		var maxBytesErr *http.MaxBytesError
		if errors.As(copyErr, &maxBytesErr) {
			writeGridV2JSON(w, http.StatusRequestEntityTooLarge, gridv2.APIError{
				Code:  gridv2.ErrCodeInvalidRequest,
				Error: "File exceeds 50MB limit",
			})
			return
		}
		writeGridV2JSON(w, http.StatusInternalServerError, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: fmt.Sprintf("Failed to write upload file: %v", copyErr),
		})
		return
	}
	if written > uploadMaxBytes {
		_ = os.Remove(filePath)
		writeGridV2JSON(w, http.StatusRequestEntityTooLarge, gridv2.APIError{
			Code:  gridv2.ErrCodeInvalidRequest,
			Error: "File exceeds 50MB limit",
		})
		return
	}
	if closeErr != nil {
		_ = os.Remove(filePath)
		writeGridV2JSON(w, http.StatusInternalServerError, gridv2.APIError{
			Code:  gridv2.ErrCodeEngineUnavailable,
			Error: fmt.Sprintf("Failed to finalize upload file: %v", closeErr),
		})
		return
	}

	writeGridV2JSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"path": filePath,
	})
}

func createUniqueUploadFile(cleanUploadsDir, timestamp, safeName string) (*os.File, string, error) {
	for attempt := 0; attempt < 1000; attempt++ {
		var finalName string
		if attempt == 0 {
			finalName = fmt.Sprintf("%s-%s", timestamp, safeName)
		} else {
			finalName = fmt.Sprintf("%s-%d-%s", timestamp, attempt, safeName)
		}
		candidate := filepath.Join(cleanUploadsDir, finalName)
		if filepath.Dir(candidate) != cleanUploadsDir {
			return nil, "", errors.New("resolved upload path escaped uploads directory")
		}
		f, err := os.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f, candidate, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", errors.New("could not allocate unique upload filename")
}
