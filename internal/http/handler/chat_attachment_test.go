package handler

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"strconv"
	"testing"
)

// Un envoi hors bornes est refusé en entier : en écarter une partie en silence
// ferait croire à l'utilisateur que l'agent a tout reçu.
func TestFormAttachmentsLimits(t *testing.T) {
	for _, tc := range []struct {
		files, size int
		ok          bool
	}{{maxChatUploadFiles, 3, true}, {maxChatUploadFiles + 1, 3, false}, {1, maxChatUploadSize - 256<<10, true}, {1, maxChatUploadSize, false}} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for i := range tc.files {
			part, err := form.CreateFormFile("attachments", strconv.Itoa(i))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(make([]byte, tc.size)); err != nil {
				t.Fatal(err)
			}
		}
		form.Close()
		r := httptest.NewRequest("POST", "/", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		files, cleanup, err := (&Handlers{}).formAttachments(httptest.NewRecorder(), r)
		cleanup()
		if (err == nil) != tc.ok || (tc.ok && len(files) != tc.files) {
			t.Errorf("%d fichiers de %d octets : %d reçus, erreur = %v", tc.files, tc.size, len(files), err)
		}
		if tc.files > maxChatUploadFiles && !errors.Is(err, errTooManyFiles) {
			t.Errorf("erreur = %v", err)
		}
	}
}
