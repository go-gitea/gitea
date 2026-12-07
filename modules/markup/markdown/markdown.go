// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bufio"
	"context"
	"errors"
	"html/template"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/common"
	"gitea.dev/modules/markup/internal"
	"gitea.dev/modules/markup/markdown/math"
	"gitea.dev/modules/setting"
	giteautil "gitea.dev/modules/util"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

var (
	renderContextKey = parser.NewContextKey()
	renderConfigKey  = parser.NewContextKey()
)

type limitWriter struct {
	w     io.Writer
	sum   int64
	limit int64
}

// Write implements the standard Write interface:
func (l *limitWriter) Write(data []byte) (int, error) {
	leftToWrite := l.limit - l.sum
	if leftToWrite < int64(len(data)) {
		n, err := l.w.Write(data[:leftToWrite])
		l.sum += int64(n)
		if err != nil {
			return n, err
		}
		return n, errors.New("rendered content too large - truncating render")
	}
	n, err := l.w.Write(data)
	l.sum += int64(n)
	return n, err
}

// newParserContext creates a parser.Context with the render context set
func newParserContext(ctx *markup.RenderContext) parser.Context {
	pc := parser.NewContext()
	pc.Set(renderContextKey, ctx)
	return pc
}

var pythonFileName = regexp.MustCompile(`^_+[A-Za-z0-9][\w.-]*?_+\.py`)

func parseEmphasisDelimiter(block text.Reader, minimum int, processor parser.DelimiterProcessor, pc parser.Context) ast.Node {
	line, segment := block.PeekLine()
	if length := len(pythonFileName.Find(line)); length > 0 { // keep filenames like "__init__.py" literal
		block.Advance(length)
		return ast.NewText(text.NewSingleLineValueFromSegment(segment.WithStop(segment.Start+length), block.Decoder()))
	}
	return parser.ParseDelimiter(block, minimum, processor, pc)
}

type sharedMarkdownRender struct {
	parser      parser.Parser
	renderer    html.Renderer
	internalVar internal.RenderVarMutable[internal.RenderInternal]
	output      *bufio.Writer // reused because Render allocates a buffer of up to 64 KiB for other writers
}

func specializedMarkdown() *sharedMarkdownRender {
	r := &sharedMarkdownRender{output: bufio.NewWriter(nil)}
	mathExtension := math.NewExtension(&r.internalVar, math.Options{
		Enabled:                  setting.Markdown.EnableMath,
		ParseInlineDollar:        setting.Markdown.MathCodeBlockOptions.ParseInlineDollar,
		ParseInlineParentheses:   setting.Markdown.MathCodeBlockOptions.ParseInlineParentheses, // this is a bad syntax "\( ... \)", it conflicts with normal markdown escaping
		ParseBlockDollar:         setting.Markdown.MathCodeBlockOptions.ParseBlockDollar,
		ParseBlockSquareBrackets: setting.Markdown.MathCodeBlockOptions.ParseBlockSquareBrackets, //  this is a bad syntax "\[ ... \]", it conflicts with normal markdown escaping
	})
	r.parser = parser.New(
		parser.WithParseDelimiterFunc(parseEmphasisDelimiter),
		common.WithHeadingAttributes(),
		parser.WithExtensions(
			extension.NewTableParser(),
			extension.NewStrikethroughParser(),
			extension.NewTaskListItemParser(),
			extension.NewDefinitionListParser(),
			common.FootnoteExtension,
			mathExtension,
		),
		parser.WithASTTransformers(util.Prioritized[parser.ASTTransformer](NewASTTransformer(&r.internalVar), 10000)),
	)
	r.renderer = html.New(
		html.WithUnsafe(),
		html.WithExtensions(
			extension.NewTableHTMLRenderer(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)),
			extension.NewStrikethroughHTMLRenderer(),
			extension.NewDefinitionListHTMLRenderer(),
			common.FootnoteExtension,
			mathExtension,
			NewHTMLRenderer(&r.internalVar),
		),
	)
	return r
}

var SharedMarkdownRenderPool = giteautil.OnceValue[*sync.Pool]{
	Func: func() *sync.Pool {
		return &sync.Pool{
			New: func() any {
				return specializedMarkdown()
			},
		}
	},
}

func acquireMarkdownRender(ctx *markup.RenderContext) (*sharedMarkdownRender, func()) {
	r, _ := SharedMarkdownRenderPool.Value().Get().(*sharedMarkdownRender)
	r.internalVar.Value = &ctx.RenderInternal
	return r, func() {
		r.internalVar.Value = nil
		r.output.Reset(nil)
		SharedMarkdownRenderPool.Value().Put(r)
	}
}

// render calls goldmark render to convert Markdown to HTML
// NOTE: The output of this method MUST get sanitized separately!!!
func render(ctx *markup.RenderContext, input io.Reader, output io.Writer) error {
	sharedRender, release := acquireMarkdownRender(ctx)
	defer release()

	lw := &limitWriter{
		w:     output,
		limit: setting.UI.MaxDisplayFileSize * 3,
	}

	buf, err := io.ReadAll(input) // no streaming by design, link reference definitions may follow their use
	if err != nil {
		log.Error("Unable to ReadAll: %v", err)
		return err
	}
	buf = giteautil.NormalizeEOL(buf)

	// FIXME: should we include a timeout to abort the renderer if it takes too long?
	defer func() {
		err := recover()
		if err == nil {
			return
		}

		log.Error("Panic in markdown: %v\n%s", err, log.Stack(2))
		escapedHTML := template.HTMLEscapeString(giteautil.UnsafeBytesToString(buf))
		_, _ = output.Write(giteautil.UnsafeStringToBytes(escapedHTML))
	}()

	pc := newParserContext(ctx)

	// Preserve original length.
	bufWithMetadataLength := len(buf)

	rc := &RenderConfig{Meta: markup.RenderMetaAsDetails}
	buf, _ = ExtractMetadataBytes(buf, rc)

	metaLength := max(bufWithMetadataLength-len(buf), 0)
	rc.metaLength = metaLength

	pc.Set(renderConfigKey, rc)

	sharedRender.output.Reset(lw)
	if err := sharedRender.renderer.Render(sharedRender.output, buf, sharedRender.parser.Parse(buf, parser.WithContext(pc))); err != nil {
		log.Error("Unable to render: %v", err)
		return err
	}

	return nil
}

// MarkupName describes markup's name
var MarkupName = "markdown"

func init() {
	markup.RegisterRenderer(Renderer{})
}

type Renderer struct{}

var _ markup.PostProcessRenderer = (*Renderer)(nil)

func (Renderer) Name() string {
	return MarkupName
}

func (Renderer) NeedPostProcess() bool { return true }

func (Renderer) FileNamePatterns() []string {
	return setting.Markdown.FileNamePatterns
}

func (Renderer) SanitizerRules() []setting.MarkupSanitizerRule {
	return []setting.MarkupSanitizerRule{}
}

func (Renderer) Render(ctx *markup.RenderContext, input io.Reader, output io.Writer) error {
	return render(ctx, input, output)
}

// Render renders Markdown to HTML with all specific handling stuff.
func Render(ctx *markup.RenderContext, input io.Reader, output io.Writer) error {
	ctx.RenderOptions.MarkupType = MarkupName
	return markup.Render(ctx, input, output)
}

// RenderString renders Markdown string to HTML with all specific handling stuff and return string
func RenderString(ctx *markup.RenderContext, content string) (template.HTML, error) {
	var buf strings.Builder
	if err := Render(ctx, strings.NewReader(content), &buf); err != nil {
		log.Warn("Unable to RenderString: %v, content: %s", err, giteautil.TruncateRunes(content, 200))
		err = nil
		return htmlutil.EscapeString(content), err
	}
	return template.HTML(buf.String()), nil
}

// FeedExcerpt returns the source of the prose rendered by a feed excerpt, truncated outside of inline markup.
func FeedExcerpt(ctx context.Context, content string) string {
	rctx := markup.NewRenderContext(ctx)
	rctx.RenderOptions.FeedExcerpt = true
	pc := newParserContext(rctx)
	pc.Set(renderConfigKey, &RenderConfig{})
	start, texts := len(content), []text.Index(nil)

	sharedRender, release := acquireMarkdownRender(rctx)
	defer release()

	mdWalker := func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if block, ok := node.(ast.BlockNode); entering && ok && len(block.Source()) > 0 {
			start = min(start, strings.LastIndexByte(content[:block.Source()[0].Start], '\n')+1)
		} else if textNode, ok := node.(*ast.Text); ok && entering && !textNode.Value.IsOwned() {
			if _, ok := node.Parent().(ast.BlockNode); ok {
				texts = append(texts, textNode.Value.Index())
			}
		}
		return ast.WalkContinue, nil
	}
	_ = ast.Walk(sharedRender.parser.ParseStringSource(content, parser.WithContext(pc)), mdWalker)

	excerpt := giteautil.EllipsisDisplayString(content[start:], 200)
	kept, ok := strings.CutSuffix(excerpt, "…")
	if excerpt == content[start:] || !ok {
		return excerpt
	}
	end := start + len(kept)
	for _, segment := range slices.Backward(texts) {
		if segment.Start < end {
			end = min(end, segment.Stop)
			break
		}
	}
	excerpt = content[start:end]
	// in case the content is in a Latin family language, we remove the last broken word.
	if lastSpaceIdx := strings.LastIndexByte(excerpt, ' '); lastSpaceIdx != -1 && len(excerpt)-lastSpaceIdx+len("…") < 15 {
		excerpt = excerpt[:lastSpaceIdx]
	}
	return excerpt + "…"
}

// RenderRaw renders Markdown to HTML without handling special links.
func RenderRaw(ctx *markup.RenderContext, input io.Reader, output io.Writer) error {
	rd, wr := io.Pipe()
	defer func() {
		_ = rd.Close()
		_ = wr.Close()
	}()

	go func() {
		if err := render(ctx, input, wr); err != nil {
			_ = wr.CloseWithError(err)
			return
		}
		_ = wr.Close()
	}()

	return markup.SanitizeReader(rd, "", output)
}

// RenderRawString renders Markdown to HTML without handling special links and return string
func RenderRawString(ctx *markup.RenderContext, content string) (string, error) {
	var buf strings.Builder
	if err := RenderRaw(ctx, strings.NewReader(content), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}
