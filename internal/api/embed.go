package api

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
)

var embedPageTemplate = template.Must(template.New("embed").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta name="color-scheme" content="dark light" />
  <title>{{.Title}}</title>
  <meta name="description" content="{{.Description}}" />
  <meta property="og:site_name" content="FluxSend" />
  <meta property="og:title" content="{{.Title}}" />
  <meta property="og:description" content="{{.Description}}" />
  <meta property="og:url" content="{{.CanonicalURL}}" />
  <meta property="og:type" content="{{.OGType}}" />
  {{if .OGImage}}<meta property="og:image" content="{{.OGImage}}" />
  <meta property="og:image:alt" content="{{.OGImageAlt}}" />{{end}}
  {{if .OGVideo}}<meta property="og:video" content="{{.OGVideo}}" />
  <meta property="og:video:type" content="{{.OGVideoType}}" />{{end}}
  {{if .OGAudio}}<meta property="og:audio" content="{{.OGAudio}}" />
  <meta property="og:audio:type" content="{{.OGAudioType}}" />{{end}}
  <meta name="twitter:card" content="{{.TwitterCard}}" />
  <meta name="twitter:title" content="{{.Title}}" />
  <meta name="twitter:description" content="{{.Description}}" />
  {{if .OGImage}}<meta name="twitter:image" content="{{.OGImage}}" />{{end}}
  {{if .NoIndex}}<meta name="robots" content="noindex, nofollow" />{{end}}
  <style>
    :root {
      color-scheme: dark;
      --bg: #0d1117;
      --panel: #161b22;
      --panel-soft: #0f141b;
      --text: #e6edf3;
      --muted: #8b949e;
      --border: #30363d;
      --border-soft: #21262d;
      --accent: #6366f1;
      --accent-hover: #4f46e5;
      --accent-soft: rgba(99, 102, 241, 0.14);
      --danger: #f85149;
      --shadow: rgba(2, 6, 23, 0.55);
    }
    @media (prefers-color-scheme: light) {
      :root {
        color-scheme: light;
        --bg: #f6f8fa;
        --panel: #ffffff;
        --panel-soft: #f6f8fa;
        --text: #1f2328;
        --muted: #57606a;
        --border: #d0d7de;
        --border-soft: #e6eaf0;
        --accent-soft: rgba(99, 102, 241, 0.1);
        --shadow: rgba(2, 6, 23, 0.12);
      }
    }
    * { box-sizing: border-box; }
    html, body { margin: 0; min-height: 100%; }
    body {
      min-height: 100vh;
      display: flex;
      flex-direction: column;
      background: var(--bg);
      color: var(--text);
      font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      line-height: 1.5;
      -webkit-font-smoothing: antialiased;
    }
    a { color: inherit; }
    .site-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 16px;
      padding: 18px 24px;
    }
    .brand {
      display: inline-flex;
      align-items: center;
      gap: 10px;
      text-decoration: none;
      font-weight: 800;
      letter-spacing: -0.03em;
      font-size: 1rem;
    }
    .brand img { width: 28px; height: 28px; display: block; }
    .brand-accent { color: var(--accent); }
    .main {
      flex: 1;
      width: 100%;
      max-width: 1120px;
      margin: 0 auto;
      padding: 12px 20px 40px;
      display: grid;
      place-items: center;
    }
    .site-footer {
      padding: 16px 24px 24px;
      color: var(--muted);
      font-size: 0.8125rem;
      text-align: center;
    }
    .site-footer a { color: var(--accent); text-decoration: none; font-weight: 600; }
    .site-footer a:hover { text-decoration: underline; }
    .viewer-shell,
    .card {
      width: 100%;
      border: 1px solid var(--border);
      border-radius: 24px;
      background: var(--panel);
      box-shadow: 0 28px 64px -40px var(--shadow);
      overflow: hidden;
    }
    .card {
      max-width: 480px;
      padding: 28px;
    }
    .card.compact { text-align: center; }
    .viewer-head {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 16px;
      padding: 20px 24px;
      border-bottom: 1px solid var(--border-soft);
    }
    .file-meta { min-width: 0; }
    .badge {
      display: inline-flex;
      align-items: center;
      padding: 4px 9px;
      border-radius: 999px;
      background: var(--accent-soft);
      color: var(--accent);
      font-size: 0.6875rem;
      font-weight: 700;
      letter-spacing: 0.08em;
      text-transform: uppercase;
    }
    h1 {
      margin: 10px 0 6px;
      font-size: clamp(1.1rem, 2.4vw, 1.35rem);
      line-height: 1.25;
      letter-spacing: -0.02em;
      overflow-wrap: anywhere;
    }
    .muted,
    .viewer-head p,
    .card p {
      margin: 0;
      color: var(--muted);
      font-size: 0.875rem;
    }
    .card h1 { margin-top: 0; }
    .card p + p { margin-top: 10px; }
    .button {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      gap: 8px;
      min-height: 40px;
      padding: 0 16px;
      border: 1px solid var(--border);
      border-radius: 10px;
      background: transparent;
      color: var(--text);
      font: inherit;
      font-size: 0.875rem;
      font-weight: 600;
      text-decoration: none;
      cursor: pointer;
      white-space: nowrap;
      transition: background-color 140ms ease, border-color 140ms ease, transform 140ms ease;
    }
    .button:hover { background: var(--accent-soft); border-color: var(--accent); }
    .button:active { transform: scale(0.985); }
    .button:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
    .button.primary { background: var(--accent); border-color: var(--accent); color: #fff; }
    .button.primary:hover { background: var(--accent-hover); border-color: var(--accent-hover); }
    .button:disabled { opacity: 0.6; cursor: progress; }
    .media-frame {
      display: grid;
      place-items: center;
      min-height: 240px;
      background: var(--panel-soft);
    }
    .media-frame.audio { padding: 40px 24px; }
    .media-frame.frame { min-height: min(78vh, 720px); }
    .media-image {
      display: block;
      max-width: 100%;
      max-height: 78vh;
      object-fit: contain;
    }
    .media-video {
      display: block;
      width: 100%;
      max-height: 78vh;
      background: #000;
    }
    .media-frame.audio audio { width: 100%; }
    .media-frame-el {
      display: block;
      width: 100%;
      height: min(78vh, 720px);
      border: 0;
      background: #fff;
    }
    .file-fallback { display: grid; justify-items: center; gap: 14px; max-width: 460px; }
    .file-icon {
      display: grid;
      place-items: center;
      width: 64px;
      height: 64px;
      border-radius: 18px;
      background: var(--accent-soft);
      color: var(--accent);
      font-size: 0.75rem;
      font-weight: 800;
      letter-spacing: 0.08em;
    }
    .error {
      margin-top: 12px;
      padding: 10px 12px;
      border: 1px solid rgba(248, 81, 73, 0.4);
      border-radius: 10px;
      background: rgba(248, 81, 73, 0.1);
      color: var(--danger);
      font-size: 0.8125rem;
    }
    .unlock-form {
      display: grid;
      gap: 10px;
      margin-top: 22px;
    }
    .unlock-form label { font-size: 0.8125rem; font-weight: 600; }
    .field-row { display: flex; gap: 10px; }
    .field-row input {
      flex: 1;
      min-width: 0;
      min-height: 42px;
      padding: 0 12px;
      border: 1px solid var(--border);
      border-radius: 10px;
      background: var(--panel-soft);
      color: var(--text);
      font: inherit;
      font-size: 0.9375rem;
    }
    .field-row input:focus { outline: 2px solid var(--accent); outline-offset: 1px; border-color: var(--accent); }
    #embed-content { margin-top: 22px; }
    #embed-content .media-frame { border: 1px solid var(--border-soft); border-radius: 14px; overflow: hidden; }
    @media (max-width: 600px) {
      .site-header { padding: 14px 16px; }
      .main { padding: 8px 14px 28px; }
      .viewer-head { flex-direction: column; padding: 16px; }
      .viewer-head .button { width: 100%; }
      .card { padding: 22px 18px; border-radius: 20px; }
      .field-row { flex-direction: column; }
      .media-frame.audio { padding: 28px 16px; }
    }
  </style>
</head>
<body>
  <header class="site-header">
    <a class="brand" href="{{.HomeURL}}" aria-label="FluxSend home">
      <img src="{{.LogoURL}}" alt="" width="28" height="28" />
      <span>FLUX<span class="brand-accent">SEND</span></span>
    </a>
  </header>
  <main class="main">
    {{if .Unavailable}}
      <section class="card compact" role="alert">
        <h1>{{.UnavailableTitle}}</h1>
        <p>{{.UnavailableMessage}}</p>
      </section>
    {{else if .PasswordProtected}}
      <section class="card">
        <span class="badge">{{.KindLabel}}</span>
        <h1>{{.FileName}}</h1>
        <p>This shared file is password protected. Enter the password to view it inline.</p>
        <form id="embed-unlock-form" class="unlock-form" data-token="{{.Token}}" data-scope="{{.Scope}}" data-media-kind="{{.MediaKind}}" data-resolve-url="{{.ResolveURL}}" data-file-name="{{.FileName}}">
          <label for="embed-password">Password</label>
          <div class="field-row">
            <input id="embed-password" name="password" type="password" autocomplete="off" required autofocus />
            <button id="embed-unlock-button" class="button primary" type="submit">View file</button>
          </div>
          <p id="embed-error" class="error" role="alert" hidden></p>
        </form>
        <div id="embed-content" hidden></div>
      </section>
    {{else}}
      <section class="viewer-shell">
        <header class="viewer-head">
          <div class="file-meta">
            <span class="badge">{{.KindLabel}}</span>
            <h1>{{.FileName}}</h1>
            <p>Shared via FluxSend · Expires {{.ExpiresAt}}</p>
          </div>
          <a class="button" href="{{.DownloadURL}}" download>Download</a>
        </header>
        {{if eq .MediaKind "image"}}
          <div class="media-frame"><img class="media-image" src="{{.ContentURL}}" alt="{{.FileName}}" /></div>
        {{else if eq .MediaKind "video"}}
          <div class="media-frame"><video class="media-video" controls playsinline preload="metadata" src="{{.ContentURL}}"></video></div>
        {{else if eq .MediaKind "audio"}}
          <div class="media-frame audio"><audio controls preload="metadata" src="{{.ContentURL}}"></audio></div>
        {{else if eq .MediaKind "pdf"}}
          <div class="media-frame frame"><iframe class="media-frame-el" src="{{.ContentURL}}" title="{{.FileName}}"></iframe></div>
        {{else if eq .MediaKind "text"}}
          <div class="media-frame frame"><iframe class="media-frame-el" src="{{.ContentURL}}" title="{{.FileName}}"></iframe></div>
        {{else}}
          <div class="media-frame">
            <div class="card compact file-fallback">
              <span class="file-icon" aria-hidden="true">FILE</span>
              <p>This file type can’t be previewed inline. Download it to view it on your device.</p>
              <a class="button primary" href="{{.DownloadURL}}" download>Download file</a>
            </div>
          </div>
        {{end}}
      </section>
    {{end}}
  </main>
  <footer class="site-footer">
    Shared securely with <a href="{{.HomeURL}}">FluxSend</a>
  </footer>
  {{if and (not .Unavailable) .PasswordProtected}}
  <script>
    (function () {
      var form = document.getElementById('embed-unlock-form');
      if (!form) return;
      var input = document.getElementById('embed-password');
      var button = document.getElementById('embed-unlock-button');
      var errorBox = document.getElementById('embed-error');
      var content = document.getElementById('embed-content');
      var mediaKind = form.dataset.mediaKind || 'file';
      var resolveUrl = form.dataset.resolveUrl || '';
      var fileName = form.dataset.fileName || 'file';

      function showError(message) {
        errorBox.textContent = message;
        errorBox.hidden = false;
      }

      function messageFor(status, code) {
        if (status === 401 || code === 'password_required') return 'Enter the share password to continue.';
        if (status === 403 && code === 'share_blocked') return 'Too many incorrect attempts. This share has been blocked.';
        if (status === 403 || code === 'wrong_password') return 'Incorrect password. Try again.';
        if (status === 404 || code === 'token_does_not_exist') return 'This shared file is no longer available.';
        if (code === 'past_expiration_time_or_does_not_exist') return 'This share link has expired.';
        return 'Could not unlock this file. Please try again.';
      }

      function mountViewer(url) {
        content.replaceChildren();
        var node;
        if (mediaKind === 'image') {
          node = document.createElement('img');
          node.className = 'media-image';
          node.alt = fileName;
          node.src = url;
        } else if (mediaKind === 'video') {
          node = document.createElement('video');
          node.className = 'media-video';
          node.controls = true;
          node.playsInline = true;
          node.preload = 'metadata';
          node.src = url;
        } else if (mediaKind === 'audio') {
          node = document.createElement('audio');
          node.controls = true;
          node.preload = 'metadata';
          node.src = url;
        } else if (mediaKind === 'pdf' || mediaKind === 'text') {
          node = document.createElement('iframe');
          node.className = 'media-frame-el';
          node.title = fileName;
          node.src = url;
        } else {
          node = document.createElement('a');
          node.className = 'button primary';
          node.href = url;
          node.target = '_blank';
          node.rel = 'noopener';
          node.textContent = 'Open file';
        }
        content.appendChild(node);
      }

      form.addEventListener('submit', async function (event) {
        event.preventDefault();
        errorBox.hidden = true;
        var password = input.value;
        if (!password) return;
        button.disabled = true;
        button.textContent = 'Unlocking…';
        try {
          var response = await fetch(resolveUrl, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ password: password }),
          });
          var payload = await response.json().catch(function () { return null; });
          if (!response.ok) {
            var code = payload && payload.msg ? String(payload.msg) : '';
            showError(messageFor(response.status, code));
            return;
          }
          var url = payload && payload.response && payload.response.url ? String(payload.response.url) : '';
          if (!url) {
            showError('Could not load this file.');
            return;
          }
          mountViewer(url);
          form.hidden = true;
          content.hidden = false;
        } catch (_error) {
          showError('Could not unlock this file. Please try again.');
        } finally {
          button.disabled = false;
          button.textContent = 'View file';
        }
      });
    })();
  </script>
  {{end}}
</body>
</html>
`))

type embedPageData struct {
	Title              string
	Description        string
	CanonicalURL       string
	OGType             string
	OGImage            string
	OGImageAlt         string
	OGVideo            string
	OGVideoType        string
	OGAudio            string
	OGAudioType        string
	TwitterCard        string
	NoIndex            bool
	Unavailable        bool
	UnavailableTitle   string
	UnavailableMessage string
	LogoURL            string
	HomeURL            string
	FileName           string
	KindLabel          string
	MediaKind          string
	ContentURL         string
	DownloadURL        string
	ResolveURL         string
	Token              string
	Scope              string
	ExpiresAt          string
	PasswordProtected  bool
}

type resolvedEmbedShare struct {
	fileName          string
	fileType          string
	expiresAt         time.Time
	passwordProtected bool
	scope             string
}

func (s *CoreHandlers) publicBaseURL(r *http.Request) string {
	if base := strings.TrimSpace(s.backendConfig.FrontendEndpoint); base != "" {
		return strings.TrimRight(base, "/")
	}
	if base := strings.TrimSpace(s.backendConfig.BackendEndpoint); base != "" {
		return strings.TrimRight(base, "/")
	}
	if r == nil {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if r.Host != "" {
		return scheme + "://" + r.Host
	}
	return ""
}

func (s *CoreHandlers) resolveEmbedShare(ctx context.Context, token string) (*resolvedEmbedShare, error) {
	info, err := s.shares.GetPublicShareInfo(ctx, token)
	if err == nil {
		return &resolvedEmbedShare{
			fileName:          info.FileName,
			fileType:          info.FileType,
			expiresAt:         info.ExpiresAt,
			passwordProtected: info.PasswordProtected,
			scope:             "personal",
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	workspaceInfo, workspaceErr := s.workspaceShares.GetPublicWorkspaceShareInfo(ctx, token)
	if workspaceErr == nil {
		return &resolvedEmbedShare{
			fileName:          workspaceInfo.FileName,
			fileType:          workspaceInfo.FileType,
			expiresAt:         workspaceInfo.ExpiresAt,
			passwordProtected: workspaceInfo.PasswordProtected,
			scope:             "workspace",
		}, nil
	}
	if errors.Is(workspaceErr, service.ErrWorkspaceShareNotFound) || errors.Is(workspaceErr, sql.ErrNoRows) {
		return nil, sql.ErrNoRows
	}
	return nil, workspaceErr
}

func embedMIMEType(fileType, fileName string) string {
	mimeType := strings.ToLower(strings.TrimSpace(strings.Split(fileType, ";")[0]))
	if mimeType == "" || mimeType == "application/octet-stream" {
		ext := strings.ToLower(path.Ext(fileName))
		if ext != "" {
			if detected := mime.TypeByExtension(ext); detected != "" {
				mimeType = strings.ToLower(strings.Split(detected, ";")[0])
			}
		}
	}
	return mimeType
}

func embedMediaKind(fileType, fileName string) string {
	mimeType := embedMIMEType(fileType, fileName)
	switch {
	case strings.HasPrefix(mimeType, "image/") && mimeType != "image/svg+xml":
		return "image"
	case strings.HasPrefix(mimeType, "video/"):
		return "video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio"
	case mimeType == "application/pdf":
		return "pdf"
	case strings.HasPrefix(mimeType, "text/") &&
		!strings.Contains(mimeType, "html") &&
		!strings.Contains(mimeType, "javascript"):
		return "text"
	default:
		return "file"
	}
}

func embedKindLabel(mediaKind string) string {
	switch mediaKind {
	case "image":
		return "Image"
	case "video":
		return "Video"
	case "audio":
		return "Audio"
	case "pdf":
		return "PDF document"
	case "text":
		return "Text file"
	default:
		return "File"
	}
}

func (s *CoreHandlers) writeEmbedPage(w http.ResponseWriter, r *http.Request, status int, data embedPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "private, max-age=0, no-store")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if err := embedPageTemplate.Execute(w, data); err != nil {
		logger.FromContext(r.Context()).Errorw("rendering embed page", "error", err)
	}
}

func (s *CoreHandlers) writeEmbedUnavailable(w http.ResponseWriter, r *http.Request, status int, token, title, message string) {
	base := s.publicBaseURL(r)
	data := embedPageData{
		Title:              title + " · FluxSend",
		Description:        message,
		CanonicalURL:       base + "/embed/" + url.PathEscape(token),
		OGType:             "website",
		OGImage:            base + "/fs.png",
		OGImageAlt:         "FluxSend",
		TwitterCard:        "summary",
		NoIndex:            true,
		Unavailable:        true,
		UnavailableTitle:   title,
		UnavailableMessage: message,
		LogoURL:            base + "/fs.png",
		HomeURL:            base + "/",
	}
	s.writeEmbedPage(w, r, status, data)
}

// publicEmbedPage renders an embeddable HTML page with Open Graph metadata and
// inline file preview for a public share link.
// @Summary View embedded shared file
// @Description Renders an HTML page with social preview metadata and inline content for a public share token.
// @Tags Sharing
// @Produce html
// @Param token path string true "Share token"
// @Success 200 {string} string "HTML embed page"
// @Failure 403 {string} string "HTML blocked page"
// @Failure 404 {string} string "HTML not found page"
// @Failure 410 {string} string "HTML expired page"
// @Router /embed/{token} [get]
func (s *CoreHandlers) publicEmbedPage(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if token == "" {
		s.writeEmbedUnavailable(w, r, http.StatusNotFound, token, "Share not found", "This shared file link doesn't exist or has been removed.")
		return
	}

	share, err := s.resolveEmbedShare(r.Context(), token)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, service.ErrWorkspaceShareNotFound):
			s.writeEmbedUnavailable(w, r, http.StatusNotFound, token, "Share not found", "This shared file link doesn't exist or has been removed.")
		case errors.Is(err, service.ErrTokenExpired):
			s.writeEmbedUnavailable(w, r, http.StatusGone, token, "Link expired", "This shared file link has expired. Ask the sender for a new one.")
		case errors.Is(err, service.ErrShareBlocked):
			s.writeEmbedUnavailable(w, r, http.StatusForbidden, token, "Access blocked", "This share has been blocked after too many incorrect password attempts.")
		default:
			logger.FromContext(r.Context()).Errorw("resolving embed share", "token", token, "error", err)
			s.writeEmbedUnavailable(w, r, http.StatusInternalServerError, token, "Could not open share", "Something went wrong while opening this shared file.")
		}
		return
	}

	base := s.publicBaseURL(r)
	displayName := path.Base(strings.ReplaceAll(share.fileName, "\\", "/"))
	if displayName == "" || displayName == "." || displayName == "/" {
		displayName = "Shared file"
	}
	mediaKind := embedMediaKind(share.fileType, displayName)
	kindLabel := embedKindLabel(mediaKind)

	contentPath := "/d/" + url.PathEscape(token)
	resolvePath := "/share/resolve/" + url.PathEscape(token)
	if share.scope == "workspace" {
		contentPath = "/workspace-d/" + url.PathEscape(token)
		resolvePath = "/workspace-shares/resolve/" + url.PathEscape(token)
	}
	contentURL := contentPath + "?mode=inline"
	downloadURL := contentPath + "?mode=download"
	absoluteContentURL := base + contentURL
	defaultImage := base + "/fs.png"
	expiresAt := share.expiresAt.UTC().Format("Jan 2, 2006 15:04 UTC")

	data := embedPageData{
		Title:             displayName + " · FluxSend",
		CanonicalURL:      base + "/embed/" + url.PathEscape(token),
		OGType:            "website",
		OGImage:           defaultImage,
		OGImageAlt:        displayName,
		TwitterCard:       "summary",
		LogoURL:           defaultImage,
		HomeURL:           base + "/",
		FileName:          displayName,
		KindLabel:         kindLabel,
		MediaKind:         mediaKind,
		ContentURL:        contentURL,
		DownloadURL:       downloadURL,
		ResolveURL:        resolvePath + "?mode=inline",
		Token:             token,
		Scope:             share.scope,
		ExpiresAt:         expiresAt,
		PasswordProtected: share.passwordProtected,
	}

	if share.passwordProtected {
		data.Title = displayName + " · Password protected · FluxSend"
		data.Description = "Enter the password to view this shared file inline on FluxSend."
	} else {
		data.Description = "View " + displayName + " inline on FluxSend."
		switch mediaKind {
		case "image":
			data.OGImage = absoluteContentURL
			data.TwitterCard = "summary_large_image"
		case "video":
			data.OGType = "video.other"
			data.OGVideo = absoluteContentURL
			data.OGVideoType = embedMIMEType(share.fileType, displayName)
		case "audio":
			data.OGType = "music.song"
			data.OGAudio = absoluteContentURL
			data.OGAudioType = embedMIMEType(share.fileType, displayName)
		}
	}

	s.writeEmbedPage(w, r, http.StatusOK, data)
}
