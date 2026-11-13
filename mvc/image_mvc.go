package mvc

import (
	"html/template"

	rawimage "github.com/ericsonweah/rawgo/primitives/image"
)

func registerImageTemplateFuncs(funcs template.FuncMap) {
	// Register view template helpers for Core Web Vitals priority image tags:
	// - {{image_lcp "/hero.jpg" "Hero" 1600 900}}
	// - {{image_lazy "/card.jpg" "Card" 640 480}}
	// - {{image_hidden_above_fold "/slide2.jpg" "Slide 2" 1200 600}}
	funcs["image_lcp"] = func(src, alt string, width, height int) template.HTML {
		out, err := rawimage.RenderImageTag(rawimage.ImageTagOptions{
			Src:      src,
			Alt:      alt,
			Width:    width,
			Height:   height,
			Priority: rawimage.PriorityHighLCP,
		})
		if err != nil {
			return ""
		}
		return template.HTML(out)
	}
	funcs["image_lazy"] = func(src, alt string, width, height int) template.HTML {
		out, err := rawimage.RenderImageTag(rawimage.ImageTagOptions{
			Src:      src,
			Alt:      alt,
			Width:    width,
			Height:   height,
			Priority: rawimage.PriorityBelowFoldLazy,
		})
		if err != nil {
			return ""
		}
		return template.HTML(out)
	}
	funcs["image_hidden_above_fold"] = func(src, alt string, width, height int) template.HTML {
		out, err := rawimage.RenderImageTag(rawimage.ImageTagOptions{
			Src:      src,
			Alt:      alt,
			Width:    width,
			Height:   height,
			Priority: rawimage.PriorityHiddenAboveFold,
		})
		if err != nil {
			return ""
		}
		return template.HTML(out)
	}
}

func (a *App) configureImageIntegration(opts *rawimage.ProcessorOptions) {
	if opts != nil {
		a.ImageProcessor = rawimage.NewProcessor(*opts)
	} else {
		a.ImageProcessor = rawimage.NewProcessor(rawimage.ProcessorOptions{
			MaxDimension:       8192,
			MaxPixels:          33_554_432,
			DefaultJPEGQuality: 85,
		})
	}
}
