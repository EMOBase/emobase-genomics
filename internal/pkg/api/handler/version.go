package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/EMOBase/emobase-genomics/internal/pkg/apires"
	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	ucversion "github.com/EMOBase/emobase-genomics/internal/pkg/usecase/version"
	"github.com/gin-gonic/gin"
)

type versionUseCase interface {
	CreateVersion(ctx context.Context, name string) (*entity.Version, error)
	DeleteVersion(ctx context.Context, name string) error
	ReleaseVersion(ctx context.Context, name string) (*ucversion.ReleaseResult, error)
	ArchiveVersion(ctx context.Context, name string) (*entity.Version, error)
	UnarchiveVersion(ctx context.Context, name string) (*entity.Version, error)
	ListVersions(ctx context.Context, speciesCode string, page, pageSize int) (*ucversion.VersionList, error)
	ListVersionsPublic(ctx context.Context, status string) ([]ucversion.VersionPublicItem, error)
	GetVersionDetail(ctx context.Context, name string) (*ucversion.VersionDetail, error)
	ListOrthologyFiles(ctx context.Context, name string, page, pageSize int) (*ucversion.OrthologyFileList, error)
}

type VersionHandler struct {
	uc versionUseCase
}

func NewVersionHandler(uc versionUseCase) *VersionHandler {
	return &VersionHandler{uc: uc}
}

// pageParams reads the `page` and `page_size` query params, falling back to
// page 1 and 20 per page (max 100) when missing or invalid.
func pageParams(c *gin.Context) (page, pageSize int) {
	page = 1
	pageSize = 20

	if p := c.Query("page"); p != "" {
		if v, err := strconv.Atoi(p); err == nil && v > 0 {
			page = v
		}
	}
	if ps := c.Query("page_size"); ps != "" {
		if v, err := strconv.Atoi(ps); err == nil && v > 0 && v <= 100 {
			pageSize = v
		}
	}
	return page, pageSize
}

func (h *VersionHandler) List(c *gin.Context) {
	page, pageSize := pageParams(c)

	result, err := h.uc.ListVersions(c.Request.Context(), c.Query("species"), page, pageSize)
	if err != nil {
		panic(err)
	}

	apires.OK(c, result)
}

func (h *VersionHandler) Release(c *gin.Context) {
	name := c.Param("name")

	v, err := h.uc.ReleaseVersion(c.Request.Context(), name)
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionNotFound) {
			apires.Fail(c, http.StatusNotFound, "version not found")
			return
		}
		if errors.Is(err, ucversion.ErrRequiredFileNotUploaded) || errors.Is(err, ucversion.ErrFileJobsNotComplete) {
			apires.Fail(c, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if failVersionArchived(c, err) {
			return
		}
		panic(err)
	}

	apires.OK(c, v)
}

// failVersionArchived replies 409 when err refuses a change to an archived
// version, and reports whether it did.
func failVersionArchived(c *gin.Context, err error) bool {
	if errors.Is(err, ucversion.ErrVersionArchived) {
		apires.Fail(c, http.StatusConflict, err.Error())
		return true
	}
	return false
}

func (h *VersionHandler) Archive(c *gin.Context) {
	v, err := h.uc.ArchiveVersion(c.Request.Context(), c.Param("name"))
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionNotFound) {
			apires.Fail(c, http.StatusNotFound, "version not found")
			return
		}
		if errors.Is(err, ucversion.ErrVersionHasActiveJobs) {
			apires.Fail(c, http.StatusUnprocessableEntity, err.Error())
			return
		}
		panic(err)
	}

	apires.OK(c, v)
}

func (h *VersionHandler) Unarchive(c *gin.Context) {
	v, err := h.uc.UnarchiveVersion(c.Request.Context(), c.Param("name"))
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionNotFound) {
			apires.Fail(c, http.StatusNotFound, "version not found")
			return
		}
		panic(err)
	}

	apires.OK(c, v)
}

func (h *VersionHandler) Detail(c *gin.Context) {
	name := c.Param("name")

	detail, err := h.uc.GetVersionDetail(c.Request.Context(), name)
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionNotFound) {
			apires.Fail(c, http.StatusNotFound, "version not found")
			return
		}
		panic(err)
	}

	apires.OK(c, detail)
}

func (h *VersionHandler) Orthologies(c *gin.Context) {
	name := c.Param("name")
	page, pageSize := pageParams(c)

	result, err := h.uc.ListOrthologyFiles(c.Request.Context(), name, page, pageSize)
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionNotFound) {
			apires.Fail(c, http.StatusNotFound, "version not found")
			return
		}
		panic(err)
	}

	apires.OK(c, result)
}

func (h *VersionHandler) Delete(c *gin.Context) {
	name := c.Param("name")

	err := h.uc.DeleteVersion(c.Request.Context(), name)
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionNotFound) {
			apires.Fail(c, http.StatusNotFound, "version not found")
			return
		}
		if errors.Is(err, ucversion.ErrCannotDeleteDefaultVersion) {
			apires.Fail(c, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if errors.Is(err, ucversion.ErrVersionHasActiveJobs) {
			apires.Fail(c, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if failVersionArchived(c, err) {
			return
		}
		panic(err)
	}

	apires.NoContent(c)
}

// ListPublic serves GET /public/versions.
//
// Deprecated: GET /versions is now public and returns the same versions with
// paging. Keep this until the frontend has migrated, then remove it.
func (h *VersionHandler) ListPublic(c *gin.Context) {
	status := c.Query("status")
	if status != "" && !ucversion.IsValidVersionStatus(status) {
		apires.Fail(c, http.StatusBadRequest, "invalid status filter")
		return
	}
	items, err := h.uc.ListVersionsPublic(c.Request.Context(), status)
	if err != nil {
		panic(err)
	}
	apires.OK(c, items)
}

func (h *VersionHandler) Create(c *gin.Context) {
	var body struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		apires.Fail(c, http.StatusBadRequest, err.Error())
		return
	}

	v, err := h.uc.CreateVersion(c.Request.Context(), body.Name)
	if err != nil {
		if errors.Is(err, ucversion.ErrVersionAlreadyExists) {
			apires.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, ucversion.ErrInvalidVersionName) {
			apires.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		panic(err)
	}

	apires.Created(c, v)
}
