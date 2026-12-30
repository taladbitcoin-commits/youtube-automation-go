package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Result  any    `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func writeRPC(resp jsonRPCResponse) {
	b, _ := json.Marshal(resp)
	fmt.Fprintf(os.Stdout, "%s\n", b)
}

func rpcToolText(id any, payload any, isErr bool) jsonRPCResponse {
	var text string
	switch v := payload.(type) {
	case string:
		text = v
	default:
		b, _ := json.MarshalIndent(v, "", "  ")
		text = string(b)
	}
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content": []map[string]string{
				{"type": "text", "text": text},
			},
			"isError": isErr,
		},
	}
}

func mcpToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "studio_list_projects",
			"description": "List YouTube Automation Studio projects from SQLite, optionally filtered by state.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"state": map[string]any{"type": "string", "description": "Optional filter: draft, review_script, queued, ready, uploaded"},
				},
			},
		},
		{
			"name":        "studio_estimate_cost",
			"description": "Estimate USD rendering cost for a planned video before spending API credits.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"count", "duration"},
				"properties": map[string]any{
					"count":    map[string]any{"type": "integer", "description": "Number of scenes (1-30)"},
					"duration": map[string]any{"type": "integer", "description": "Seconds per scene (1-120)"},
					"voice":    map[string]any{"type": "boolean", "description": "Enable ElevenLabs TTS voiceover"},
				},
			},
		},
		{
			"name":        "studio_create_plan",
			"description": "Create a new storyboard plan using local Ollama (provider='ollama') or OpenRouter.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"idea"},
				"properties": map[string]any{
					"idea":             map[string]any{"type": "string"},
					"count":            map[string]any{"type": "integer"},
					"duration":         map[string]any{"type": "integer"},
					"provider":         map[string]any{"type": "string", "description": "ollama (local) or openrouter"},
					"pause_for_review": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			"name":        "studio_export_pack",
			"description": "Generate a Review ZIP pack (video, subtitles, thumbnails, metadata.json, social_copy.md, manifest.json) on disk.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"project_id"},
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string"},
				},
			},
		},
	}
}

// RunMCPServer runs a stdio JSON-RPC 2.0 MCP server so AI agents can control Studio directly.
// All diagnostic logs go to os.Stderr to keep os.Stdout strictly valid JSON-RPC.
func RunMCPServer(st *Studio) error {
	scanner := bufio.NewScanner(os.Stdin)
	buf := make([]byte, 0, 1024*1024)
	scanner.Buffer(buf, 8*1024*1024)

	fmt.Fprintln(os.Stderr, "YouTube Automation Studio MCP server listening on stdio...")

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req jsonRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}

		switch req.Method {
		case "initialize":
			writeRPC(jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo": map[string]string{
						"name":    "youtube-automation-studio-go",
						"version": "1.1.0",
					},
					"capabilities": map[string]any{
						"tools": map[string]any{},
					},
				},
			})

		case "notifications/initialized":
			// No response required for notifications.

		case "ping":
			writeRPC(jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})

		case "tools/list":
			writeRPC(jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result:  map[string]any{"tools": mcpToolDefinitions()},
			})

		case "tools/call":
			var call struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &call); err != nil {
				writeRPC(rpcToolText(req.ID, "invalid tools/call params: "+err.Error(), true))
				continue
			}
			writeRPC(handleMCPToolCall(st, req.ID, call.Name, call.Arguments))

		default:
			if req.ID != nil {
				writeRPC(jsonRPCResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error: &struct {
						Code    int    `json:"code"`
						Message string `json:"message"`
					}{Code: -32601, Message: "Method not found: " + req.Method},
				})
			}
		}
	}
	return scanner.Err()
}

func handleMCPToolCall(st *Studio, id any, name string, args map[string]any) jsonRPCResponse {
	switch name {
	case "studio_list_projects":
		items, err := st.List()
		if err != nil {
			return rpcToolText(id, err.Error(), true)
		}
		stateFilter, _ := args["state"].(string)
		out := make([]map[string]any, 0, len(items))
		for _, p := range items {
			if stateFilter != "" && p.State != stateFilter {
				continue
			}
			out = append(out, map[string]any{
				"id":     p.ID,
				"title":  p.Title,
				"state":  p.State,
				"scenes": len(p.Scenes),
			})
		}
		return rpcToolText(id, map[string]any{"projects": out}, false)

	case "studio_estimate_cost":
		count := 4
		dur := 7
		if v, ok := args["count"].(float64); ok {
			count = int(v)
		}
		if v, ok := args["duration"].(float64); ok {
			dur = int(v)
		}
		voice, _ := args["voice"].(bool)
		return rpcToolText(id, estimateCost(count, dur, voice, 0, 0, 0, 0), false)

	case "studio_create_plan":
		provider, _ := args["provider"].(string)
		if strings.EqualFold(provider, "ollama") {
			oc := NewOllamaClient("", "")
			res, err := oc.PlanStoryboardLocal(args)
			if err != nil {
				return rpcToolText(id, err.Error(), true)
			}
			p := st.Defaults()
			p.Idea, _ = args["idea"].(string)
			p.Title, _ = res["title"].(string)
			p.Description, _ = res["description"].(string)
			p.Bible, _ = res["bible"].(string)
			if v, ok := args["count"].(float64); ok && int(v) > 0 {
				p.Count = int(v)
			}
			if v, ok := args["duration"].(float64); ok && int(v) > 0 {
				p.Duration = int(v)
			}
			// Map storyboard scenes returned by Ollama into the project.
			if rawScenes, ok := res["scenes"].([]any); ok {
				for _, raw := range rawScenes {
					sc, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					scene := Scene{Duration: p.Duration}
					scene.Title, _ = sc["title"].(string)
					scene.Prompt, _ = sc["prompt"].(string)
					scene.Narration, _ = sc["narration"].(string)
					if v, ok := sc["duration"].(float64); ok && int(v) > 0 {
						scene.Duration = int(v)
					}
					p.Scenes = append(p.Scenes, scene)
				}
			}
			if len(p.Scenes) > 0 {
				p.Count = len(p.Scenes)
			}
			if pause, _ := args["pause_for_review"].(bool); pause {
				p.State = "review_script"
			}
			if err := st.Save(&p); err != nil {
				return rpcToolText(id, err.Error(), true)
			}
			return rpcToolText(id, map[string]any{"id": p.ID, "title": p.Title, "state": p.State}, false)
		}
		p, err := st.Plan(args)
		if err != nil {
			return rpcToolText(id, err.Error(), true)
		}
		return rpcToolText(id, map[string]any{"id": p.ID, "title": p.Title, "state": p.State}, false)

	case "studio_export_pack":
		pid, _ := args["project_id"].(string)
		p, err := st.Get(pid)
		if err != nil {
			return rpcToolText(id, err.Error(), true)
		}
		outDir := filepath.Join(st.DataDir, "exports")
		zipPath, manifest, err := exportReviewZipToFile(outDir, p)
		if err != nil {
			return rpcToolText(id, err.Error(), true)
		}
		return rpcToolText(id, map[string]any{
			"zip_path": zipPath,
			"files":    len(manifest.Files),
		}, false)

	default:
		return rpcToolText(id, "Unknown tool: "+name, true)
	}
}
