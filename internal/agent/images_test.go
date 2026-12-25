package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/comfy"
)

func TestGatewayImages(t *testing.T) {
	png, err := os.ReadFile("../app/tray.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range comfy.Families() {
		if f.Kind != comfy.Image {
			continue
		}
		t.Run(f.ID, func(t *testing.T) {
			for _, custom := range []bool{false, true} {
				d := comfy.Deployment{Family: f.ID, UNet: "colaunch/x__y/x.gguf", Model: "test-model"}
				p := comfy.Params{Prompt: `negative_prompt "lora" {"param":"unet"} 中文`, Seed: 0}
				args := map[string]any{"prompt": p.Prompt, "seed": p.Seed}
				if custom {
					d.LoRA, d.LoRAStrength = "colaunch/a__b/test.safetensors", 0.75
					p.Count, p.Width, p.Height, p.Steps, p.Seed = 2, 768, 512, 12, 987654321
					args["n"], args["size"], args["steps"], args["seed"] = p.Count, "768x512", p.Steps, p.Seed
					args["model"], args["response_format"] = d.Model, "b64_json"
					if f.Negative {
						p.Negative = "prompt"
						args["negative_prompt"] = p.Negative
					}
					if f.ID != "flux1-schnell" {
						p.CFG = 3.25
						args["cfg"] = p.CFG
					}
				}
				want := f.Workflow(comfy.Models{UNet: d.UNet, LoRA: d.LoRA, LoRAStrength: d.LoRAStrength}, p)
				var polls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Host == "override.invalid" {
						t.Error("forwarded client headers")
					}
					switch r.Method + " " + r.URL.Path {
					case "GET /userdata/colaunch.json":
						json.NewEncoder(w).Encode(d)
					case "POST /prompt":
						var req struct{ Prompt map[string]any }
						if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
							t.Error(err)
						}
						got, _ := json.Marshal(req.Prompt)
						expected, _ := json.Marshal(want.API())
						if !bytes.Equal(got, expected) {
							t.Errorf("workflow mismatch (custom=%v)\ngot %s\nwant %s", custom, got, expected)
						}
						io.WriteString(w, `{"prompt_id":"job"}`)
					case "GET /history/job":
						if polls.Add(1) == 1 && f.ID == "qwen-image" && !custom {
							io.WriteString(w, `{}`)
							return
						}
						var files []map[string]string
						for i := range f.Fill(p).Count {
							files = append(files, map[string]string{"type": "output", "subfolder": "colaunch", "filename": fmt.Sprintf("test %d.png", i)})
						}
						images, _ := json.Marshal(files)
						fmt.Fprintf(w, `{"job":{"status":{"status_str":"success","completed":true},"outputs":{"%s":{"images":%s}}}}`, want.Nodes[len(want.Nodes)-1].ID, images)
					case "GET /view":
						q := r.URL.Query()
						if q.Get("type") != "output" || q.Get("subfolder") != "colaunch" || !strings.HasPrefix(q.Get("filename"), "test ") {
							t.Errorf("unexpected view %v", q)
						}
						w.Write(png)
					default:
						t.Errorf("unexpected endpoint %s", r.URL)
					}
				}))
				defer server.Close()
				base, runtime, stop := startGateway(t, server, "comfyui", "", "")
				res := gatewayRequest(t, "GET", base+"/v1/models/", gatewayTestKey, nil, 200)
				var models struct {
					Object string
					Data   []struct{ ID string }
				}
				if json.NewDecoder(res.Body).Decode(&models) != nil || models.Object != "list" || len(models.Data) != 1 || models.Data[0].ID != d.Model {
					t.Fatalf("unexpected models: %+v", models)
				}
				body, _ := json.Marshal(args)
				res = gatewayRequest(t, "POST", base+"/v1/images/generations/", gatewayTestKey, body, 200)
				var out struct {
					Created int64
					Data    []struct {
						PNG []byte `json:"b64_json"`
					}
				}
				if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.Created == 0 || len(out.Data) != f.Fill(p).Count {
					t.Fatalf("unexpected images response: %v, %d images", err, len(out.Data))
				}
				for _, item := range out.Data {
					if !bytes.Equal(item.PNG, png) {
						t.Fatal("image bytes changed")
					}
				}
				if _, err := os.Stat(runtime.activity); err != nil {
					t.Error(err)
				}
				stop()
			}
		})
	}
}

func TestGatewayImagesLimits(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/userdata/colaunch.json" {
			t.Errorf("unexpected endpoint %s", r.URL)
		}
		io.WriteString(w, `{"family":"flux1-schnell","unet":"x.gguf"}`)
	}))
	defer server.Close()
	base, _, _ := startGateway(t, server, "comfyui", "", "")
	url := base + "/v1/images/generations"
	gatewayRequest(t, "GET", base+"/v1/models", "", nil, 401)
	gatewayRequest(t, "POST", url, "wrong", []byte(`{"prompt":"x"}`), 401)
	if calls.Load() != 0 {
		t.Fatal("unauthenticated request reached ComfyUI")
	}
	gatewayRequest(t, "POST", url, gatewayTestKey, []byte(strings.Repeat(" ", 65537)), 413)
	gatewayRequest(t, "POST", url, gatewayTestKey, []byte(`{"prompt":"x","model":"wrong"}`), 404)
	for _, body := range []string{
		`{`, `[]`, `{}`, `{"prompt":" "}`, `{"prompt":{}}`, `{"prompt":"` + strings.Repeat("x", 4097) + `"}`,
		`{"prompt":"x","workflow":{}}`, `{"prompt":"x","response_format":"url"}`, `{"prompt":"x","quality":"hd"}`,
		`{"prompt":"x","size":"2048x2048","n":2}`, `{"prompt":"x","size":"513x512"}`, `{"prompt":"x","size":"256x4096"}`,
		`{"prompt":"x","n":true}`, `{"prompt":"x","n":5}`, `{"prompt":"x","steps":101}`, `{"prompt":"x","steps":0}`,
		`{"prompt":"x","seed":-2}`, `{"prompt":"x","seed":9223372036854775808}`, `{"prompt":"x","cfg":NaN}`,
		`{"prompt":"x","negative_prompt":"y"}`, `{"prompt":"x","cfg":2}`,
	} {
		gatewayRequest(t, "POST", url, gatewayTestKey, []byte(body), 400)
	}
}

func TestGatewayImagesFailure(t *testing.T) {
	var mode atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userdata/colaunch.json":
			if mode.Load() == "video" {
				io.WriteString(w, `{"family":"wan21-t2v","unet":"wan.gguf"}`)
				return
			}
			io.WriteString(w, `{"family":"flux1-schnell","unet":"x.gguf"}`)
		case "/prompt":
			switch mode.Load() {
			case "video":
				t.Error("queued video")
			case "redirect":
				http.Redirect(w, r, "/unexpected", 307)
			case "reject":
				http.Error(w, "private diagnostic", 400)
			default:
				io.WriteString(w, `{"prompt_id":"job"}`)
			}
		case "/history/job":
			if mode.Load() == "execution" {
				io.WriteString(w, `{"job":{"status":{"status_str":"error","messages":[["execution_error",{"exception_message":"private diagnostic"}]]}}}`)
				return
			}
			g := comfy.FamilyByID("flux1-schnell").Workflow(comfy.Models{UNet: "x.gguf"}, comfy.Params{})
			node, folder := g.Nodes[len(g.Nodes)-1].ID, "colaunch"
			switch mode.Load() {
			case "preview":
				node = "unexpected"
			case "traversal":
				folder = "../private"
			}
			file := fmt.Sprintf(`{"filename":"x.png","subfolder":"%s","type":"output"}`, folder)
			if mode.Load() == "extra" {
				file += "," + file
			}
			fmt.Fprintf(w, `{"job":{"status":{"completed":true},"outputs":{"%s":{"images":[%s]}}}}`, node, file)
		case "/view":
			switch mode.Load() {
			case "oversize":
				w.Header().Set("Content-Length", "16777217")
			case "invalid":
				io.WriteString(w, "private diagnostic")
			default:
				t.Errorf("unexpected download %s", r.URL)
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
		}
	}))
	defer server.Close()
	base, _, _ := startGateway(t, server, "comfyui", "", "")
	for _, scenario := range []string{"video", "redirect", "reject", "execution", "preview", "traversal", "extra", "oversize", "invalid"} {
		mode.Store(scenario)
		res := gatewayRequest(t, "POST", base+"/v1/images/generations", gatewayTestKey, []byte(`{"prompt":"private prompt"}`), 502)
		data, _ := io.ReadAll(res.Body)
		if bytes.Contains(data, []byte("private")) || !bytes.Contains(data, []byte("image_backend_error")) {
			t.Errorf("%s: %s", scenario, data)
		}
	}
}

func TestGatewayImagesDisconnect(t *testing.T) {
	poll := make(chan struct{}, 1)
	cancel := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userdata/colaunch.json":
			io.WriteString(w, `{"family":"z-image","unet":"x.gguf"}`)
		case "/prompt":
			io.WriteString(w, `{"prompt_id":"only-this"}`)
		case "/history/only-this":
			select {
			case poll <- struct{}{}:
			default:
			}
			io.WriteString(w, `{}`)
		case "/queue", "/interrupt":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			b, _ := json.Marshal(body)
			cancel <- r.URL.Path + string(b)
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
		}
	}))
	defer server.Close()
	base, _, _ := startGateway(t, server, "comfyui", "", "")
	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"prompt":"test"}`
	fmt.Fprintf(conn, "POST /v1/images/generations HTTP/1.1\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n%s", gatewayTestKey, len(body), body)
	select {
	case <-poll:
	case <-time.After(3 * time.Second):
		t.Fatal("never polled")
	}
	conn.Close()
	for _, want := range []string{`/queue{"delete":["only-this"]}`, `/interrupt{"prompt_id":"only-this"}`} {
		select {
		case got := <-cancel:
			if got != want {
				t.Fatalf("unexpected cancellation: %s", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("job not cancelled")
		}
	}
}
