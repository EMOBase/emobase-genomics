package panics_test

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/parser/fasta"
	"github.com/EMOBase/emobase-genomics/internal/pkg/parser/gff3"
	"github.com/EMOBase/emobase-genomics/internal/pkg/parser/text"
	synonymparser "github.com/EMOBase/emobase-genomics/internal/pkg/usecase/synonym/parser"
)

// panicCtx panics on its at-th Done call. A parser goroutine calls Done for
// each value it sends, and the goroutines it reads from do so before it.
type panicCtx struct {
	context.Context
	at    int32
	calls atomic.Int32
}

func (c *panicCtx) Done() <-chan struct{} {
	if c.calls.Add(1) == c.at {
		panic("injected")
	}
	return c.Context.Done()
}

func drain[T any](values <-chan T, errs <-chan error) error {
	for range values {
	}
	return <-errs
}

// Every parser reads its file in a goroutine of its own, where the worker's
// own recovery can't reach: a panic there stops the worker with every job it
// is running. Each goroutine must report it as a parse error instead, which
// fails the job. Without its Catch, the case here crashes the test binary.
func TestParsers_ReportAPanicAsAnError(t *testing.T) {
	synonyms := func(p synonymparser.ISynonymParser) func(context.Context, io.Reader) error {
		return func(ctx context.Context, r io.Reader) error { return drain(p.Parse(ctx, r)) }
	}
	const gene = "chr1\tt\tgene\t1\t9\t.\t+\t.\tID=G1\n"
	for _, tc := range []struct {
		name  string
		at    int32 // the Done call made by the goroutine under test
		file  string
		parse func(context.Context, io.Reader) error
	}{
		{"text lines", 1, "a\n", func(ctx context.Context, r io.Reader) error { return drain(text.ReadLines(ctx, r)) }},
		{"GFF3 records", 2, gene, func(ctx context.Context, r io.Reader) error { return drain(gff3.ReadGFF3Records(ctx, r)) }},
		{"FASTA records", 2, ">a\n", func(ctx context.Context, r io.Reader) error { return drain(fasta.ReadFastaRecords(ctx, r)) }},
		{"GFF3 synonyms", 3, gene, synonyms(synonymparser.NewGFF3SynonymParser("Tcas", "ID", 0, 0, nil))},
		{"FlyBase synonyms", 1, "FBgn1\tDmel\tv\n", synonyms(synonymparser.NewFlyBaseSynonymParser("Dmel"))},
		{"FlyBase gene map", 1, "FBgn1\tFBtr1\tFBpp1\n", synonyms(synonymparser.NewFlyBaseGeneRNAProteinMapParser("Dmel"))},
		{"dsRNA mapping", 1, "iB_1,TC1\n", synonyms(synonymparser.NewIBTCParser("Tcas"))},
		{"user-defined synonyms", 1, "gene_id,type,synonym\nTC1,a,b\n", synonyms(synonymparser.NewCustomCSVParser("Tcas"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := tc.parse(&panicCtx{Context: ctx, at: tc.at}, strings.NewReader(tc.file))
			if err == nil || !strings.Contains(err.Error(), "panic: injected") {
				t.Errorf("error %v, want the panic", err)
			}
		})
	}
}
