package openai

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConvertImageEditRequestMultipart verifies that ConvertImageRequest
// re-serializes multipart image edit requests with all fields (including
// stream) and the file intact, both when the form was already parsed and when
// it must be re-parsed from the reusable body.
func TestConvertImageEditRequestMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newMultipartContext := func(t *testing.T, prompt string) *gin.Context {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("model", "gpt-image-1"))
		require.NoError(t, writer.WriteField("prompt", prompt))
		require.NoError(t, writer.WriteField("stream", "true"))
		require.NoError(t, writer.WriteField("partial_images", "3"))
		part, err := writer.CreateFormFile("image", "input.png")
		require.NoError(t, err)
		_, err = part.Write([]byte("fake image"))
		require.NoError(t, err)
		require.NoError(t, writer.WriteField("complexity", "low"))
		for _, name := range []string{"mask", "markup"} {
			part, err := writer.CreateFormFile(name, name+".png")
			require.NoError(t, err)
			_, err = part.Write([]byte("fake " + name))
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return c
	}

	convertAndReplay := func(t *testing.T, c *gin.Context, prompt string) {
		info := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeImagesEdits,
		}
		request := dto.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: prompt,
			Stream: common.GetPointer(true),
		}

		converted, err := (&Adaptor{}).ConvertImageRequest(c, info, request)
		require.NoError(t, err)
		convertedBody, ok := converted.(*bytes.Buffer)
		require.True(t, ok)

		replayedRequest := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(convertedBody.Bytes()))
		replayedRequest.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		require.NoError(t, replayedRequest.ParseMultipartForm(32<<20))

		require.Equal(t, "gpt-image-1", replayedRequest.PostForm.Get("model"))
		require.Equal(t, prompt, replayedRequest.PostForm.Get("prompt"))
		require.Equal(t, "true", replayedRequest.PostForm.Get("stream"))
		require.Equal(t, "3", replayedRequest.PostForm.Get("partial_images"))
		require.Len(t, replayedRequest.MultipartForm.File["image"], 1)
		require.Equal(t, "low", replayedRequest.PostForm.Get("complexity"))
		require.Len(t, replayedRequest.MultipartForm.File["mask"], 1)
		require.Len(t, replayedRequest.MultipartForm.File["markup"], 1)

		file, err := replayedRequest.MultipartForm.File["image"][0].Open()
		require.NoError(t, err)
		defer file.Close()
		fileBytes, err := io.ReadAll(file)
		require.NoError(t, err)
		require.Equal(t, []byte("fake image"), fileBytes)
	}

	t.Run("with pre-parsed form", func(t *testing.T) {
		prompt := "edit this image"
		c := newMultipartContext(t, prompt)
		require.NoError(t, c.Request.ParseMultipartForm(32<<20))

		convertAndReplay(t, c, prompt)
	})

	t.Run("re-parses reusable body when form is missing", func(t *testing.T) {
		prompt := "edit without pre-parsed form"
		c := newMultipartContext(t, prompt)

		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		c.Request.Body = io.NopCloser(storage)
		c.Request.MultipartForm = nil
		c.Request.PostForm = nil

		convertAndReplay(t, c, prompt)
	})

	// An upstream refuses an image part whose declared type does not match its
	// bytes (400 "'image' content does not match its declared image type"),
	// as for a JPEG uploaded under a .png name.
	t.Run("each image part declares the type of its bytes", func(t *testing.T) {
		jpegBytes := []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00jpeg bytes")
		pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRpng bytes")
		for _, tc := range []struct {
			name, filename string
			content        []byte
			want           string
		}{
			{"JPEG bytes under a .png name", "photo.png", jpegBytes, "image/jpeg"},
			{"PNG bytes under a .jpg name", "photo.jpg", pngBytes, "image/png"},
			{"bytes of no known image type keep the name's type", "photo.webp", []byte("fake image"), "image/webp"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var body bytes.Buffer
				writer := multipart.NewWriter(&body)
				require.NoError(t, writer.WriteField("model", "edit-model"))
				require.NoError(t, writer.WriteField("prompt", "p"))
				for _, name := range []string{"image", "mask"} {
					part, err := writer.CreateFormFile(name, tc.filename)
					require.NoError(t, err)
					_, err = part.Write(tc.content)
					require.NoError(t, err)
				}
				require.NoError(t, writer.Close())
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
				c.Request.Header.Set("Content-Type", writer.FormDataContentType())
				require.NoError(t, c.Request.ParseMultipartForm(32<<20))

				converted, err := (&Adaptor{}).ConvertImageRequest(c, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesEdits}, dto.ImageRequest{Model: "edit-model", Prompt: "p"})
				require.NoError(t, err)

				replayed := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(converted.(*bytes.Buffer).Bytes()))
				replayed.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
				require.NoError(t, replayed.ParseMultipartForm(32<<20))
				for _, name := range []string{"image", "mask"} {
					require.Len(t, replayed.MultipartForm.File[name], 1)
					header := replayed.MultipartForm.File[name][0]
					assert.Equal(t, tc.want, header.Header.Get("Content-Type"), name)
					assert.Equal(t, tc.filename, header.Filename, name)
					file, err := header.Open()
					require.NoError(t, err)
					content, err := io.ReadAll(file)
					_ = file.Close()
					require.NoError(t, err)
					assert.Equal(t, tc.content, content, name)
				}
			})
		}
	})
}
