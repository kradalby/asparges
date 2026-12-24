package server

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kradalby/asparges/images"
	"github.com/kradalby/asparges/site"
)

// maxUploadBody is the upload limit plus room for the multipart framing,
// enforced on the request before anything is read.
const maxUploadBody = images.MaxUpload + 1<<20

// maxStatusIDs bounds one status poll.
const maxStatusIDs = 100

type rectJSON struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type photographerJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type statusJSON struct {
	State        string `json:"state"`
	Done         int    `json:"done"`
	Total        int    `json:"total"`
	PreviewReady bool   `json:"previewReady"`
	Reason       string `json:"reason"`
}

type photoJSON struct {
	ID           int64                  `json:"id"`
	Width        int                    `json:"width"`
	Height       int                    `json:"height"`
	Alt          string                 `json:"alt"`
	Caption      string                 `json:"caption"`
	Photographer *photographerJSON      `json:"photographer"`
	PreviewURL   string                 `json:"previewUrl"`
	ThumbURL     string                 `json:"thumbUrl"`
	Crops        map[string]rectJSON    `json:"crops"`
	Quality      map[string]qualityJSON `json:"quality"`
	Status       statusJSON             `json:"status"`
	UpdatedAt    string                 `json:"updatedAt"`
	Version      int64                  `json:"version"`
}

// qualityJSON is the sharpness rule of one kind, and how this photo fares.
type qualityJSON struct {
	MinWidth   int  `json:"minWidth"`
	SharpWidth int  `json:"sharpWidth"`
	Soft       bool `json:"soft"`
}

// quality judges what the public pages draw for each kind: the kind's crop,
// or a centred one where none was chosen. Without a share crop the link
// preview uses the banner, so a missing share image is never soft.
func quality(p site.Photo) map[string]qualityJSON {
	out := map[string]qualityJSON{}

	for _, k := range []images.Kind{images.Card, images.Banner, images.Share, images.Full} {
		ref, err := images.RefFor(p.Image(), k)
		out[string(k)] = qualityJSON{MinWidth: k.MinWidth(), SharpWidth: k.SharpWidth(), Soft: err == nil && k.Soft(ref.Width)}
	}

	return out
}

func toPhotographerJSON(p site.Photographer) photographerJSON {
	return photographerJSON{ID: p.ID, Name: p.Name, URL: p.URL}
}

func (s *Server) photoJSON(p site.Photo) photoJSON {
	img := p.Image()
	out := photoJSON{
		ID: p.ID, Width: p.Width, Height: p.Height, Alt: p.Alt, Caption: p.Caption,
		PreviewURL: images.PreviewURL(img),
		ThumbURL:   images.ThumbURL(img),
		Crops:      map[string]rectJSON{},
		Quality:    quality(p),
		Status:     s.photoStatus(p),
		UpdatedAt:  stamp(p.UpdatedAt),
		Version:    p.Version,
	}

	if p.Photographer != nil {
		out.Photographer = new(toPhotographerJSON(*p.Photographer))
	}

	// A kind never set shows where the crop tool starts, so the app never
	// computes a default itself.
	for _, k := range images.CropKinds {
		r, ok := p.Crops[k]
		if !ok {
			r = images.CentredCrop(k, p.Width, p.Height)
		}

		out.Crops[string(k)] = rectJSON{X: r.X, Y: r.Y, W: r.W, H: r.H}
	}

	return out
}

func (s *Server) photoStatus(p site.Photo) statusJSON {
	st := s.cfg.Admin.Photos.Status(p.Image())
	out := statusJSON{Done: st.Ready, Total: st.Total, PreviewReady: st.Preview != ""}

	switch st.State {
	case images.StateReady:
		out.State = stateReady
	case images.StateFailed:
		out.State, out.Reason = stateFailed, cmp.Or(reasons[st.Reason].code, codeInternal)
	case images.StateQueued, images.StatePreparing:
		out.State = statePreparing
	}

	return out
}

func (s *Server) photoRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /admin/api/photos", s.uploadPhoto)
	mux.HandleFunc("GET /admin/api/photos/status", s.photoStatuses)
	mux.HandleFunc("GET /admin/api/photos/{id}", s.withPhoto(func(w http.ResponseWriter, r *http.Request, p site.Photo) {
		s.writeJSON(w, r, http.StatusOK, s.photoJSON(p))
	}))
	mux.HandleFunc("PUT /admin/api/photos/{id}", s.withPhoto(s.updatePhoto))
	mux.HandleFunc("PUT /admin/api/photos/{id}/crops", s.withPhoto(s.setCrops))
	mux.HandleFunc("POST /admin/api/photos/{id}/prepare", s.withPhoto(s.preparePhoto))
	mux.HandleFunc("DELETE /admin/api/photos/{id}", s.withPhoto(s.deletePhoto))

	mux.HandleFunc("GET /admin/api/photographers", s.listPhotographers)
	mux.HandleFunc("POST /admin/api/photographers", s.savePhotographer)
	mux.HandleFunc("PUT /admin/api/photographers/{id}", s.savePhotographer)

	mux.HandleFunc("GET /admin/api/gallery", s.writeGallery)
	mux.HandleFunc("PUT /admin/api/gallery", s.setGallery)
}

// pathID reads the {id} of a route; a malformed one is an unknown id.
func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("id %q: %w", r.PathValue("id"), site.ErrNotFound)
	}

	return id, nil
}

func (s *Server) withPhoto(h func(http.ResponseWriter, *http.Request, site.Photo)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r)
		if err == nil {
			var p site.Photo
			if p, err = s.cfg.Store.Photo(r.Context(), id); err == nil {
				h(w, r, p)
				return
			}
		}

		s.apiFail(w, r, err, nil)
	}
}

// uploadPhoto streams the "file" part through images.Intake, which stores
// it as received once it has proven to be a photo the site can use.
func (s *Server) uploadPhoto(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if r.ContentLength > maxUploadBody {
		s.writeProblems(w, r, http.StatusRequestEntityTooLarge, []problem{{Code: codeTooLarge}}, nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBody)

	mr, err := r.MultipartReader()
	if err != nil {
		s.apiFail(w, r, fmt.Errorf("%w: %s", errBadRequest, err.Error()), nil)
		return
	}

	var (
		p       site.Photo
		created bool
		rowErr  error
	)

	record := func(o images.Original) error {
		p, created, rowErr = s.cfg.Store.AddPhoto(ctx, site.Photo{SHA256: o.SHA256, MIME: o.MIME, Width: o.Width, Height: o.Height})
		return rowErr
	}

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			s.apiFail(w, r, fmt.Errorf("%w: no file part", errBadRequest), nil)
			return
		}

		if err != nil {
			s.uploadFailed(w, r, err)
			return
		}

		if part.FormName() != "file" {
			continue
		}

		_, err = s.cfg.Admin.Photos.Intake(ctx, part, record)
		if rowErr != nil {
			s.apiFail(w, r, rowErr, nil)
			return
		}

		if err != nil {
			s.uploadFailed(w, r, err)
			return
		}

		break
	}

	s.Changed(p.SHA256)
	s.audit(r, "photo uploaded", "photo", p.ID, "sha256", p.SHA256, "new", created)

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	s.writeJSON(w, r, status, s.photoJSON(p))
}

// uploadFailed answers a refused upload with the codes docs/admin-api.md
// gives the app; an upload the client gave up on gets no answer at all.
func (s *Server) uploadFailed(w http.ResponseWriter, r *http.Request, err error) {
	var tooBig *http.MaxBytesError

	var code string

	status := http.StatusRequestEntityTooLarge

	switch {
	case errors.As(err, &tooBig):
		code = codeTooLarge
	case r.Context().Err() != nil:
		return
	default:
		reason := reasons[images.ReasonOf(err)]
		code, status = reason.code, reason.status
	}

	if code == "" {
		s.apiFail(w, r, err, nil)
		return
	}

	s.cfg.Log.InfoContext(r.Context(), "admin: upload refused", "code", code, "user", userOf(r.Context()).Login, "err", err)
	s.writeProblems(w, r, status, []problem{{Code: code}}, nil)
}

// photoStatuses is the cheap poll: ids in, states out, unknown ids left out.
func (s *Server) photoStatuses(w http.ResponseWriter, r *http.Request) {
	var ids []int64

	for f := range strings.SplitSeq(r.URL.Query().Get("ids"), ",") {
		if f == "" {
			continue
		}

		id, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			s.apiFail(w, r, fmt.Errorf("%w: id %q", errBadRequest, f), nil)
			return
		}

		ids = append(ids, id)
	}

	if len(ids) > maxStatusIDs {
		s.apiFail(w, r, fmt.Errorf("%w: %d ids, at most %d", errBadRequest, len(ids), maxStatusIDs), nil)
		return
	}

	out := map[string]statusJSON{}

	for _, id := range ids {
		p, err := s.cfg.Store.Photo(r.Context(), id)
		if errors.Is(err, site.ErrNotFound) {
			continue
		}

		if err != nil {
			s.apiFail(w, r, err, nil)
			return
		}

		out[strconv.FormatInt(id, 10)] = s.photoStatus(p)
	}

	s.writeJSON(w, r, http.StatusOK, map[string]any{"statuses": out})
}

func (s *Server) preparePhoto(w http.ResponseWriter, r *http.Request, p site.Photo) {
	st := s.photoStatus(p)

	if st.State == stateFailed {
		s.cfg.Admin.Photos.Enqueue(p.SHA256)
		s.audit(r, "photo retried", "photo", p.ID)
		st = s.photoStatus(p)
	}

	s.writeJSON(w, r, http.StatusAccepted, st)
}

func (s *Server) updatePhoto(w http.ResponseWriter, r *http.Request, p site.Photo) {
	var in struct {
		Alt string `json:"alt"`
		// Left out (nil) keeps the stored caption.
		Caption        *string `json:"caption"`
		PhotographerID *int64  `json:"photographerId"`
		Version        int64   `json:"version"`
	}

	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	p.Alt, p.Photographer, p.Version = in.Alt, nil, in.Version
	if in.Caption != nil {
		p.Caption = *in.Caption
	}

	if in.PhotographerID != nil {
		ph, err := s.cfg.Store.Photographer(r.Context(), *in.PhotographerID)
		if err != nil {
			s.apiFail(w, r, &bodyError{key: "photographerId", photoID: p.ID, err: err}, nil)
			return
		}

		p.Photographer = &ph
	}

	p, err := s.cfg.Store.UpdatePhoto(r.Context(), p)
	if err != nil {
		s.writeFailed(w, r, err, 0)
		return
	}

	s.Changed()
	s.audit(r, "photo described", "photo", p.ID)
	s.writeJSON(w, r, http.StatusOK, s.photoJSON(p))
}

// setCrops checks every crop in the body against the photo and the kind's
// output sizes (the trust boundary for crops), then writes all or none.
func (s *Server) setCrops(w http.ResponseWriter, r *http.Request, p site.Photo) {
	var in map[string]rectJSON
	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	crops := map[images.Kind]images.Rect{}

	var errs []error

	for _, k := range slices.Sorted(maps.Keys(in)) {
		c := in[k]
		kind, rect := images.Kind(k), images.Rect{X: c.X, Y: c.Y, W: c.W, H: c.H}

		if err := images.ValidateCrop(kind, p.Width, p.Height, rect); err != nil {
			errs = append(errs, &bodyError{key: k, err: err})
			continue
		}

		crops[kind] = rect
	}

	if err := errors.Join(errs...); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	// Nothing to store, so no page changes either.
	if len(crops) == 0 {
		s.writeJSON(w, r, http.StatusOK, s.photoJSON(p))
		return
	}

	p, err := s.cfg.Store.SetCrops(r.Context(), p.ID, crops)
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	s.Changed(p.SHA256)
	s.audit(r, "photo cropped", "photo", p.ID, "kinds", slices.Sorted(maps.Keys(crops)))
	s.writeJSON(w, r, http.StatusOK, s.photoJSON(p))
}

func (s *Server) deletePhoto(w http.ResponseWriter, r *http.Request, p site.Photo) {
	usedBy, err := s.cfg.Store.RemovePhoto(r.Context(), p.ID)
	if err != nil {
		var extra map[string]any
		if len(usedBy) > 0 {
			refs := make([]map[string]any, len(usedBy))
			for i, e := range usedBy {
				refs[i] = map[string]any{"id": e.ID, "title": e.Title}
			}

			extra = map[string]any{"usedBy": refs}
		}

		s.apiFail(w, r, err, extra)

		return
	}

	s.Changed(p.SHA256)
	s.audit(r, "photo deleted", "photo", p.ID, "sha256", p.SHA256)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listPhotographers(w http.ResponseWriter, r *http.Request) {
	ps, err := s.cfg.Store.Photographers(r.Context())
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	out := make([]photographerJSON, len(ps))
	for i, p := range ps {
		out[i] = toPhotographerJSON(p)
	}

	s.writeJSON(w, r, http.StatusOK, map[string]any{"photographers": out})
}

// savePhotographer creates (POST) or corrects (PUT {id}) a photographer. A
// name someone else has is answered with that one, for the app to offer.
func (s *Server) savePhotographer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}

	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	p := site.Photographer{Name: in.Name, URL: in.URL}

	var (
		err    error
		status = http.StatusCreated
	)

	if r.Method == http.MethodPut {
		status = http.StatusOK
		if p.ID, err = pathID(r); err == nil {
			p, err = s.cfg.Store.UpdatePhotographer(r.Context(), p)
		}
	} else {
		p, err = s.cfg.Store.CreatePhotographer(r.Context(), p)
	}

	if errors.Is(err, site.ErrPhotographerTaken) {
		var extra map[string]any
		if ph, err := s.cfg.Store.PhotographerByName(r.Context(), in.Name); err == nil {
			extra = map[string]any{"existing": toPhotographerJSON(ph)}
		}

		s.apiFail(w, r, err, extra)

		return
	}

	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	s.Changed()
	s.audit(r, "photographer saved", "photographer", p.ID, "name", p.Name)
	s.writeJSON(w, r, status, toPhotographerJSON(p))
}

func (s *Server) writeGallery(w http.ResponseWriter, r *http.Request) {
	ps, err := s.cfg.Store.Gallery(r.Context())
	if err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	s.writeGalleryPhotos(w, r, ps)
}

func (s *Server) writeGalleryPhotos(w http.ResponseWriter, r *http.Request, ps []site.Photo) {
	out := make([]photoJSON, len(ps))
	for i, p := range ps {
		out[i] = s.photoJSON(p)
	}

	s.writeJSON(w, r, http.StatusOK, map[string]any{"photos": out})
}

// setGallery replaces the whole gallery: add, remove and reorder are all
// this one write, made from the gallery as the app last read it (seen).
func (s *Server) setGallery(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PhotoIDs *[]int64 `json:"photoIds"`
		Seen     *[]int64 `json:"seen"`
	}

	if err := readJSON(w, r, &in); err != nil {
		s.apiFail(w, r, err, nil)
		return
	}

	// A body without the list must not empty the gallery, nor one without
	// what it was made from drop a photo someone else added.
	if in.PhotoIDs == nil || in.Seen == nil {
		s.apiFail(w, r, fmt.Errorf("%w: photoIds and seen are required", errBadRequest), nil)
		return
	}

	ids := *in.PhotoIDs
	seen := map[int64]bool{}
	photos := make([]site.Photo, 0, len(ids))

	for _, id := range ids {
		if seen[id] {
			s.apiFail(w, r, &site.FieldError{PhotoID: id, Err: site.ErrDuplicatePhoto}, nil)
			return
		}

		seen[id] = true

		p, err := s.cfg.Store.Photo(r.Context(), id)
		if err != nil {
			s.apiFail(w, r, &site.FieldError{PhotoID: id, Err: err}, nil)
			return
		}

		photos = append(photos, p)
	}

	if err := s.cfg.Store.SetGallery(r.Context(), ids, *in.Seen); err != nil {
		s.writeFailed(w, r, err, 0)
		return
	}

	s.Changed()
	s.audit(r, "gallery saved", "photos", ids)
	// The order this write stored, not a read after it: the app takes the
	// answer as its own order, and a photo added after the commit would read
	// as one she took out.
	s.writeGalleryPhotos(w, r, photos)
}
