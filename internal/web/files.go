package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

// maxUpload is Signal's own limit for an attachment.
const maxUpload = 100 << 20

// inlineTypes are the only attachment types shown inside the page.
// Everything else, especially HTML and SVG, is a download.
var inlineTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"audio/mpeg": true, "audio/ogg": true, "audio/opus": true, "audio/wav": true, "audio/x-wav": true,
	"audio/aac": true, "audio/mp4": true, "audio/x-m4a": true,
	"video/mp4": true, "video/webm": true, "video/x-m4v": true, "video/quicktime": true, "video/3gpp": true,
}

// avatarTypes are the picture types accepted as an avatar.
var avatarTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

func (s *Server) attachmentsDir() string { return filepath.Join(s.cfg.DataDir, "attachments") }

// attachmentData returns the content of one attachment: our own copy
// for what was sent from here, otherwise from signal-cli.
//
// ponytail: whole files in memory (at most 100 MB each); stream local
// ones if that ever hurts.
func (s *Server) attachmentData(ctx context.Context, att signal.Attachment, chatID string) ([]byte, error) {
	if att.LocalPath != "" {
		// Only ever from our own directory.
		return os.ReadFile(filepath.Join(s.attachmentsDir(), filepath.Base(att.LocalPath)))
	}
	return s.client.GetAttachment(ctx, att.ID, chatID)
}

// sendRequest makes what signal-cli needs to send a message.
func (s *Server) sendRequest(ctx context.Context, m signal.Message) (signal.SendRequest, error) {
	req := signal.SendRequest{Text: m.Text}
	if m.Quote != nil {
		q := *m.Quote
		q.Text = s.plainText(q.Text, q.Mentions, nil, false)
		req.Quote = &q
	}
	for _, att := range m.Attachments {
		data, err := s.attachmentData(ctx, att, m.ChatID)
		if err != nil {
			return req, fmt.Errorf("attachment %s: %w", att.Filename, err)
		}
		// signal-cli decodes the name; a plain comma or semicolon in it
		// would cut the header short.
		req.Attachments = append(req.Attachments, fmt.Sprintf("data:%s;filename=%s;base64,%s",
			mediaType(att.ContentType), url.QueryEscape(att.Filename), base64.StdEncoding.EncodeToString(data)))
	}
	return req, nil
}

// mediaType returns a content type in lower case without parameters.
func mediaType(contentType string) string {
	t, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "application/octet-stream"
	}
	return t
}

// handleAttachment serves one attachment of a stored message.
func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request) {
	msg, ok := s.store.GetByID(r.URL.Query().Get("message_id"))
	index := intParam(r, "index")
	if !ok || index >= int64(len(msg.Attachments)) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	att := msg.Attachments[index]
	data, err := s.attachmentData(r.Context(), att, msg.ChatID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	contentType, disposition := mediaType(att.ContentType), "inline"
	if !inlineTypes[contentType] {
		contentType, disposition = "application/octet-stream", "attachment"
	}
	name := att.Filename
	if name == "" {
		name = "attachment"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	// Leave no copies of messages in the browser's cache.
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// picture is what we know of a chat's picture.
type picture struct {
	data  []byte    // nil = there is none, as far as we know
	askAt time.Time // when to ask signal-cli again
}

// handleAvatar serves a chat's picture, or 204 when there is none (yet).
// It never waits for signal-cli, which may have to ask Signal's servers:
// a browser opens only six connections to us, and with all of them
// waiting for pictures nothing else would load. The page gets a
// "picture" event when there is a new one.
func (s *Server) handleAvatar(w http.ResponseWriter, r *http.Request) {
	chatID := chatIDParam(w, r)
	if chatID == "" {
		return
	}
	s.avatarMu.Lock()
	p := s.avatars[chatID]
	if time.Now().After(p.askAt) {
		p.askAt = time.Now().Add(6 * time.Hour) // signal-cli keeps a profile as long
		s.avatars[chatID] = p
		go s.loadAvatar(chatID)
	}
	s.avatarMu.Unlock()
	if p.data == nil {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(p.data))
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(p.data)
}

// loadAvatar asks signal-cli for a picture, a few at a time, and tells
// the page if it is not the one we had.
func (s *Server) loadAvatar(chatID string) {
	s.avatarSlots <- struct{}{}
	defer func() { <-s.avatarSlots }()
	ctx, cancel := s.operation()
	defer cancel()
	data, err := s.client.GetAvatar(ctx, chatID)
	if !avatarTypes[http.DetectContentType(data)] {
		data = nil
	}
	s.avatarMu.Lock()
	p := s.avatars[chatID]
	changed := false
	if err != nil && !errors.Is(err, signal.ErrNoAvatar) {
		p.askAt = time.Now().Add(time.Minute) // it may work next time
	} else if changed = !bytes.Equal(p.data, data); changed {
		p.data = data
	}
	s.avatars[chatID] = p
	s.avatarMu.Unlock()
	if changed {
		s.broadcast(broadcastEvent{Kind: "picture", ChatID: chatID})
	}
}

// handleUpload stores a file under data_dir/attachments and returns its
// name there for /api/send. We keep it: signal-cli cannot give back what
// it sent.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	parts, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form")
		return
	}
	for {
		part, err := parts.NextPart()
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing file field")
			return
		}
		if part.FormName() != "file" {
			continue
		}
		name, size, err := s.saveUpload(part.FileName(), part)
		switch {
		case isTooLarge(err) || size > maxUpload:
			writeError(w, http.StatusRequestEntityTooLarge, "files can be 100 MB at most")
		case err != nil:
			writeError(w, http.StatusInternalServerError, err.Error())
		default:
			writeJSON(w, http.StatusOK, map[string]any{"filename": name, "size": size, "content_type": typeByName(name)})
		}
		return
	}
}

// saveUpload writes a file under a new unique name. Nothing is left
// behind when that fails or the file is too big.
func (s *Server) saveUpload(original string, src io.Reader) (name string, size int64, err error) {
	if err := os.MkdirAll(s.attachmentsDir(), 0o700); err != nil {
		return "", 0, err
	}
	var f *os.File
	for {
		name = fmt.Sprintf("%d-%s", time.Now().UnixNano(), cleanFilename(original))
		f, err = os.OpenFile(filepath.Join(s.attachmentsDir(), name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", 0, err
		}
	}
	size, err = io.Copy(f, io.LimitReader(src, maxUpload+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil || size > maxUpload {
		_ = os.Remove(f.Name())
	}
	return name, size, err
}

// cleanFilename makes a name safe to use in our directory and short
// enough for the file system, keeping its extension.
func cleanFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == utf8.RuneError {
			return -1
		}
		return r
	}, filepath.Base(name))
	if strings.Trim(name, ". ") == "" {
		return "file"
	}
	const longest = 150 // bytes; file systems allow 255
	if len(name) > longest {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = strings.ToValidUTF8(name[:longest-len(ext)], "") + ext
	}
	return name
}

// uploadedFile describes a file stored by handleUpload.
func (s *Server) uploadedFile(name string) (signal.Attachment, error) {
	// A bare name only: nothing outside our directory.
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return signal.Attachment{}, errors.New("invalid name")
	}
	info, err := os.Stat(filepath.Join(s.attachmentsDir(), name))
	if err != nil || !info.Mode().IsRegular() {
		return signal.Attachment{}, errors.New("the uploaded file is gone")
	}
	size := info.Size()
	original := name[strings.Index(name, "-")+1:]
	return signal.Attachment{ContentType: typeByName(original), Filename: original, LocalPath: name, Size: &size}, nil
}

// typeByName guesses a file's type from its name. The common media
// types are listed because the system's table differs between machines.
func typeByName(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if t, ok := map[string]string{
		".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
		".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime", ".3gp": "video/3gpp",
		".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
		".m4a": "audio/mp4", ".aac": "audio/aac",
		".pdf": "application/pdf", ".txt": "text/plain", ".zip": "application/zip",
	}[ext]; ok {
		return t
	}
	return mediaType(mime.TypeByExtension(ext))
}
