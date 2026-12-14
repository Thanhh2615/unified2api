package hub

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"unified2api/internal/buildinfo"
)

func (s *AdminServer) handleDataExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read export payload.")
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(input.Password) == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Current admin password is required to export data.")
		return
	}
	if !s.auth.VerifyAdminPassword(input.Password) {
		writeAuthError(w, http.StatusUnauthorized, "invalid_credentials", "Current password is incorrect.")
		return
	}

	tmpZip, err := os.CreateTemp("", "u2a-export-*.zip")
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "export_failed", "Could not allocate temporary backup archive.")
		return
	}
	tmpPath := tmpZip.Name()
	defer os.Remove(tmpPath)

	if _, err := ExportDataBackupZip(r.Context(), s.store, buildinfo.Version, tmpZip); err != nil {
		_ = tmpZip.Close()
		writeAuthError(w, http.StatusInternalServerError, "export_failed", err.Error())
		return
	}
	if _, err := tmpZip.Seek(0, io.SeekStart); err != nil {
		_ = tmpZip.Close()
		writeAuthError(w, http.StatusInternalServerError, "export_failed", "Could not rewind backup archive.")
		return
	}
	stat, err := tmpZip.Stat()
	if err != nil {
		_ = tmpZip.Close()
		writeAuthError(w, http.StatusInternalServerError, "export_failed", "Could not stat backup archive.")
		return
	}
	defer tmpZip.Close()

	filename := fmt.Sprintf("unified2api-backup-%s.zip", time.Now().UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", stat.Size()))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, tmpZip)
}

func (s *AdminServer) handleDataImport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.restarting.Load() {
		writeAuthError(w, http.StatusConflict, "restart_in_progress", "A process restart is already in progress.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxDataImportZipBytes+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not parse multipart backup upload.")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	password := r.FormValue("password")
	if strings.TrimSpace(password) == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Current admin password is required to import data.")
		return
	}
	if !s.auth.VerifyAdminPassword(password) {
		writeAuthError(w, http.StatusUnauthorized, "invalid_credentials", "Current password is incorrect.")
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Backup archive file is required.")
		return
	}
	defer file.Close()

	tmpZip, err := os.CreateTemp("", "u2a-import-*.zip")
	if err != nil {
		writeAuthError(w, http.StatusInternalServerError, "import_failed", "Could not allocate temporary upload file.")
		return
	}
	tmpPath := tmpZip.Name()
	defer os.Remove(tmpPath)

	copied, err := io.Copy(tmpZip, io.LimitReader(file, MaxDataImportZipBytes+1))
	closeErr := tmpZip.Close()
	if err != nil || closeErr != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Failed to read uploaded backup archive.")
		return
	}
	if copied > MaxDataImportZipBytes {
		writeAuthError(w, http.StatusRequestEntityTooLarge, "archive_too_large", "Backup archive exceeds the 64 MiB upload limit.")
		return
	}

	res, err := StageDataImportZip(r.Context(), tmpPath, s.store.Path(), s.store.DataDir())
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_backup", err.Error())
		return
	}

	res.BootID = s.bootID
	res.RequiresRelogin = true
	if s.onRestart == nil {
		res.Manual = true
		res.Restarting = false
		writeAuthJSON(w, http.StatusOK, res)
		return
	}
	if !s.restarting.CompareAndSwap(false, true) {
		writeAuthError(w, http.StatusConflict, "restart_in_progress", "A process restart is already in progress.")
		return
	}

	res.Restarting = true
	res.Manual = false
	writeAuthJSON(w, http.StatusOK, res)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	trigger := s.onRestart
	go func() {
		// Allow HTTP response bytes to reach the browser before graceful shutdown closes listeners.
		time.Sleep(250 * time.Millisecond)
		trigger()
	}()
}
