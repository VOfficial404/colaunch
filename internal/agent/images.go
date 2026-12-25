package agent

import (
	_ "embed"
	"encoding/json"
	"strconv"

	"colaunch/internal/comfy"
)

//go:embed images.py
var imagesPython string

var imagesGatewayScript = buildImagesScript()

// Keep the deployed gateway independent of the desktop app. Generate the
// graphs here so loader names, wiring and sampler settings follow comfy.
func buildImagesScript() string {
	families := map[string]any{}
	for _, f := range comfy.Families() {
		if f.Kind != comfy.Image {
			continue
		}
		d := f.Fill(comfy.Params{})
		graphs := map[string]any{}
		for _, lora := range []string{"", "lora"} {
			m := comfy.Models{UNet: "unet", LoRA: lora}
			p := comfy.Params{Prompt: "prompt", Negative: "negative_prompt", Steps: 1, CFG: 2}
			graphs[lora] = imageTemplate(f, m, p)
			// These families change graph topology with the sampling options.
			switch f.ID {
			case "qwen-image-2.1-turbo":
				p.Steps = d.Steps
				graphs[lora+"/default"] = imageTemplate(f, m, p)
			case "z-image", "z-image-turbo":
				p.Negative, p.CFG = "", 1
				graphs[lora+"/zero"] = imageTemplate(f, m, p)
			}
		}
		families[f.ID] = map[string]any{"defaults": d, "step": max(f.Step, 8), "negative": f.Negative,
			"guidance": f.ID != "flux1-schnell", "graphs": graphs}
	}
	data, err := json.Marshal(families)
	if err != nil {
		panic(err)
	}
	return imagesPython + "\nIMAGE_FAMILIES = json.loads(" + strconv.QuoteToASCII(string(data)) + ")\n"
}

func imageTemplate(f *comfy.Family, m comfy.Models, p comfy.Params) map[string]any {
	g := f.Workflow(m, p)
	// Mark only direct inputs of the generated graph. In particular, FLUX
	// uses a fixed sampler CFG even when its guidance is configurable.
	for _, node := range g.Nodes {
		for key, value := range node.Inputs {
			var field string
			switch key {
			case "unet_name":
				field = "unet"
			case "lora_name":
				field = "lora"
			case "strength_model":
				field = "lora_strength"
			case "text", "prompt", "negative_prompt":
				field = value.(string)
			case "width", "height", "steps":
				field = key
			case "batch_size":
				field = "n"
			case "seed", "noise_seed":
				field = "seed"
			case "cfg", "guidance":
				if value == p.CFG {
					field = "cfg"
				}
			}
			if field != "" {
				node.Inputs[key] = map[string]string{"param": field}
			}
		}
	}
	return g.API()
}
