package handlers

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type promotionSettings struct {
	defaultID *uint64
}

func (s promotionSettings) SetDefaultVersion(context.Context, uint64) error { return nil }
func (s promotionSettings) GetDefaultVersionID(context.Context) (*uint64, error) {
	return s.defaultID, nil
}

type promotionPromoter struct {
	promoted []string
	err      error
}

func (p *promotionPromoter) SetDefaultView(_ context.Context, assemblyID string) error {
	p.promoted = append(p.promoted, assemblyID)
	return p.err
}

func uint64Ptr(v uint64) *uint64 { return &v }

func TestPromoteAssemblyViewIfDefault(t *testing.T) {
	asm := uint64(4)
	job := entity.Job{VersionID: 2, AssemblyVersionID: &asm}

	cases := map[string]struct {
		defaultID *uint64
		want      []string
	}{
		"current default promotes": {defaultID: uint64Ptr(2), want: []string{"v2a4"}},
		"other version is default": {defaultID: uint64Ptr(9)},
		"no default configured":    {defaultID: nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			promoter := &promotionPromoter{}
			promoteAssemblyViewIfDefault(context.Background(), promotionSettings{defaultID: tc.defaultID}, promoter, job)
			if !slices.Equal(promoter.promoted, tc.want) {
				t.Errorf("promoted %v, want %v", promoter.promoted, tc.want)
			}
		})
	}
}

func TestPromoteAssemblyViewIfDefault_BestEffortAndMissingAssembly(t *testing.T) {
	asm := uint64(4)
	defaultID := uint64(2)

	promoter := &promotionPromoter{err: errors.New("script failed")}
	// Errors are logged and swallowed; no panic/return error path.
	promoteAssemblyViewIfDefault(context.Background(), promotionSettings{defaultID: &defaultID}, promoter,
		entity.Job{VersionID: 2, AssemblyVersionID: &asm})
	if !slices.Equal(promoter.promoted, []string{"v2a4"}) {
		t.Fatalf("promoted %v, want [v2a4]", promoter.promoted)
	}

	promoter.promoted = nil
	promoteAssemblyViewIfDefault(context.Background(), promotionSettings{defaultID: &defaultID}, promoter,
		entity.Job{VersionID: 2})
	if len(promoter.promoted) != 0 {
		t.Errorf("nil assembly promoted %v", promoter.promoted)
	}
}

type promotionJobs struct{ IJobRepository }

func (promotionJobs) FindDoneByAssemblyVersionAndTypes(context.Context, uint64, []string) ([]entity.Job, error) {
	return nil, nil
}

func (promotionJobs) FindByAssemblyVersionID(context.Context, uint64) ([]entity.Job, error) {
	return nil, nil
}

func TestSetupFNAJBrowse2Handler_OnCompletePromotesWhenDefault(t *testing.T) {
	asm := uint64(4)
	defaultID := uint64(2)
	promoter := &promotionPromoter{}
	h := NewSetupFNAJBrowse2Handler(promotionJobs{}, promotionSettings{defaultID: &defaultID}, promoter)

	if err := h.OnComplete(context.Background(), entity.Job{ID: 9, VersionID: 2, AssemblyVersionID: &asm}, nil); err != nil {
		t.Fatalf("FNA OnComplete: %v", err)
	}
	if !slices.Equal(promoter.promoted, []string{"v2a4"}) {
		t.Errorf("promoted %v, want [v2a4]", promoter.promoted)
	}
}

func TestJBrowseHandlers_OnCompletePromoteWhenDefault(t *testing.T) {
	asm := uint64(4)
	defaultID := uint64(2)
	job := entity.Job{ID: 9, VersionID: 2, AssemblyVersionID: &asm}

	promoter := &promotionPromoter{}
	if err := NewSetupGFFJBrowse2Handler(nil, promotionJobs{}, promotionSettings{defaultID: &defaultID}, promoter).
		OnComplete(context.Background(), job, nil); err != nil {
		t.Fatalf("GFF OnComplete: %v", err)
	}
	if err := NewJBrowseTrackHandler(promotionJobs{}, promotionSettings{defaultID: &defaultID}, promoter).
		OnComplete(context.Background(), job, nil); err != nil {
		t.Fatalf("track OnComplete: %v", err)
	}
	if want := []string{"v2a4", "v2a4"}; !slices.Equal(promoter.promoted, want) {
		t.Errorf("promoted %v, want %v", promoter.promoted, want)
	}
}
