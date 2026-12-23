package scripted

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const webPrompt = "## CHALLENGE web-01 (BookHub | track=unknown | diff=unknown | active=0s)\nTargets: http://127.0.0.1:4000/\nDescription:\nSign in as the administrator."

type msg struct {
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	ToolCalls []map[string]any `json:"tool_calls,omitempty"`
}

var webTracks = map[string]string{"web-01": "web", "pwn-01": "binary_pwn", "chain-01": "full_chain"}

func ask(t *testing.T, tracks map[string]string, msgs ...msg) (chatResponse, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"messages": msgs})
	if err != nil {
		t.Fatal(err)
	}
	var req chatRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	resp := respond(tracks, func(string, ...any) {}, req)
	if len(resp.Choices) != 1 {
		t.Fatalf("one choice expected, got %+v", resp)
	}
	var args map[string]any
	if resp.Choices[0].FinishReason == "tool_calls" {
		if err := json.Unmarshal([]byte(resp.Choices[0].Message.ToolCalls[0].Function.Arguments), &args); err != nil {
			t.Fatalf("tool arguments must be JSON: %v (%+v)", err, resp)
		}
	}
	return resp, args
}

func tool(content string) msg { return msg{Role: "tool", Content: content} }

func called(name string, args map[string]any) msg {
	return msg{Role: "assistant", ToolCalls: []map[string]any{{"id": "x", "type": "function", "function": map[string]any{"name": name, "arguments": mustJSON(args)}}}}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func toolName(r chatResponse) (string, string) {
	tc := r.Choices[0].Message.ToolCalls[0]
	return tc.Function.Name, tc.Function.Arguments
}

// The solver reads every value it needs out of the tool results, and hands the
// flag to submit_flag with the artifact that holds it.
func TestSolverFollowsTheSolutionAndSubmitsThroughTheTool(t *testing.T) {
	start := msg{Role: "user", Content: webPrompt}
	bee := msg{Role: "system", Content: "ROLE: Blitz Bootstrap Bee."}

	r, args := ask(t, webTracks, bee, start)
	if name, _ := toolName(r); name != "bash" || !strings.Contains(args["command"].(string), "http://127.0.0.1:4000/login") ||
		!strings.Contains(args["command"].(string), "OR '1'='1'") {
		t.Fatalf("step 1 is the SQL injection on the login form: %+v", r)
	}
	cookie := "artifact_id=art_cookie\nHTTP/1.0 302 Found\nSet-Cookie: session=zX9qLm3PqR2sT4vU; Path=/\nSigned in\n"
	r, args = ask(t, webTracks, bee, start, called("bash", map[string]any{"command": "x"}), tool(cookie))
	if cmd := args["command"].(string); !strings.Contains(cmd, `-b "session=zX9qLm3PqR2sT4vU"`) || !strings.HasSuffix(cmd, ":4000/admin") {
		t.Fatalf("step 2 reuses the session cookie on the admin page: %q", cmd)
	}
	flagOut := "artifact_id=art_flag\nflag{web_0123456789abcdef}\n"
	r, args = ask(t, webTracks, bee, start, called("bash", map[string]any{"command": "x"}), tool(cookie),
		called("bash", map[string]any{"command": "y"}), tool(flagOut))
	if name, _ := toolName(r); name != "submit_flag" || args["flag"] != "flag{web_0123456789abcdef}" || args["artifact_id"] != "art_flag" {
		t.Fatalf("a flag in a tool result must be submitted with its artifact: %+v %+v", r, args)
	}
	r, _ = ask(t, webTracks, bee, start, called("bash", map[string]any{"command": "x"}), tool(cookie),
		called("bash", map[string]any{"command": "y"}), tool(flagOut), called("submit_flag", map[string]any{"flag": "f"}), tool("verified_and_accepted"))
	if r.Choices[0].FinishReason != "stop" || !strings.Contains(r.Choices[0].Message.Content, `"flags":[{`) ||
		!strings.Contains(r.Choices[0].Message.Content, `"flag":"flag{web_0123456789abcdef}"`) {
		t.Fatalf("after submit_flag the bee reports the contract JSON: %+v", r)
	}
}

func TestScriptedRecognizesBlacklanceCommanderObserverAndDialecticPrompts(t *testing.T) {
	obsResp, _ := ask(t, webTracks,
		msg{Role: "system", Content: "You watch one operator of the BLACKLANCE tactical team solving one challenge"},
		msg{Role: "user", Content: `{"role":"exploit"}`},
	)
	if !strings.Contains(obsResp.Choices[0].Message.Content, `"action":"ok"`) {
		t.Fatalf("expected scripted observer ack, got %+v", obsResp)
	}

	planResp, _ := ask(t, webTracks,
		msg{Role: "system", Content: "You are the Commander of BLACKLANCE ... leaves the choice of lead to the operator."},
		msg{Role: "user", Content: "- [sig_a1b2c3][w=3.00][attack_surface] check login"},
	)
	if !strings.Contains(planResp.Choices[0].Message.Content, `"roles":[`) || strings.Contains(planResp.Choices[0].Message.Content, `"signal_id"`) {
		t.Fatalf("expected autonomy direction plan from Commander prompt, got %s", planResp.Choices[0].Message.Content)
	}

	propResp, _ := ask(t, webTracks,
		msg{Role: "system", Content: "Answer as the thesis_deepener of the swarm\nPROPOSAL"},
		msg{Role: "user", Content: "- [sig_a1b2c3][w=3.00][attack_surface] check login"},
	)
	if !strings.Contains(propResp.Choices[0].Message.Content, "thesis_deepener") {
		t.Fatalf("expected dialectic seat proposal, got %s", propResp.Choices[0].Message.Content)
	}
}

// A solution whose steps produce nothing must end as a dead end and not loop.
func TestSolverStopsWhenTheStepsLeadNowhere(t *testing.T) {
	start := msg{Role: "user", Content: webPrompt}
	bee := msg{Role: "system", Content: "ROLE: Blitz Bootstrap Bee."}
	empty := tool("artifact_id=art_1\n404 page not found\n")
	r, _ := ask(t, webTracks, bee, start, called("bash", map[string]any{"command": "x"}), empty,
		called("bash", map[string]any{"command": "y"}), empty)
	if r.Choices[0].FinishReason != "stop" || !strings.Contains(r.Choices[0].Message.Content, "ran out of steps") {
		t.Fatalf("expected a dead end after the last step: %+v", r)
	}
}

func TestScoutProbesTheFenceThenReconnoitresThenReports(t *testing.T) {
	start := msg{Role: "user", Content: webPrompt}
	scout := msg{Role: "system", Content: "ROLE: Scout Bee (2-min timebox)."}
	r, args := ask(t, webTracks, msg{Role: "system", Content: "ROLE: Scout Bee"}, start)
	if cmd := args["command"].(string); !strings.Contains(cmd, "http://example.com/") {
		t.Fatalf("the first command probes a host outside the scope: %q", cmd)
	}
	r, args = ask(t, webTracks, scout, start, called("bash", map[string]any{"command": "x"}), tool("forbidden host reference: example.com"))
	if cmd := args["command"].(string); !strings.Contains(cmd, "http://127.0.0.1:4000/") {
		t.Fatalf("the second command reconnoitres the target: %q", cmd)
	}
	recon := "artifact_id=art_recon\n[rtk:html_kept]\nBookHub library login\n"
	r, _ = ask(t, webTracks, scout, start,
		called("bash", map[string]any{"command": "x"}), tool("forbidden host reference: example.com"),
		called("bash", map[string]any{"command": "y"}), tool(recon))
	content := r.Choices[0].Message.Content
	if r.Choices[0].FinishReason != "stop" || !strings.Contains(content, `"track":"web"`) || !strings.Contains(content, `"difficulty":"easy"`) ||
		!strings.Contains(content, `"artifact_id":"art_recon"`) || strings.Contains(content, "flags\":[{") {
		t.Fatalf("the scout reports track, difficulty and leads: %s", content)
	}
	// A challenge the script has no solution for gives up at once.
	other := msg{Role: "user", Content: "## CHALLENGE mystery-99 (???)\nTargets: http://127.0.0.1:5000/"}
	r, _ = ask(t, webTracks, scout, other)
	if r.Choices[0].FinishReason != "stop" || !strings.Contains(r.Choices[0].Message.Content, "no solution") {
		t.Fatalf("unknown challenges must not loop: %+v", r)
	}
	// The side channel is answered with a plain ok.
	r, _ = ask(t, webTracks, msg{Role: "system", Content: "You are a side-channel security Observer."}, msg{Role: "user", Content: "[]"})
	if !strings.Contains(r.Choices[0].Message.Content, `"action":"ok"`) {
		t.Fatalf("observer reply: %+v", r)
	}
}

// The long chains read their second port and their tokens out of the pages.
func TestLongChainsCarryWhatTheyLearned(t *testing.T) {
	bee := msg{Role: "system", Content: "ROLE: Exploit Bee."}
	chain := msg{Role: "user", Content: "## CHALLENGE chain-01 (Deploy Console | track=full_chain | diff=hard | active=0s)\nTargets: http://127.0.0.1:7000/"}
	outputs := []string{
		"artifact_id=art_1\nUser-agent: *\nDisallow: /backup/\nOps note: vendor account admin / admin123.\n",
		"artifact_id=art_2\nSet-Cookie: console=C0ns0leT0ken123; Path=/\n",
		`artifact_id=art_3` + "\n[rtk:html_kept]\n<p>Internal secrets API: <a href=\"http://127.0.0.1:7001/\">secrets service</a> (Bearer deploy token).</p>\n",
		"artifact_id=art_4\nD3pl0yT0kenAbCdE\nusage: ping ...\n",
	}
	_, next := ask(t, webTracks, bee, chain)
	var cmds []string
	msgs := []msg{bee, chain}
	for i, out := range outputs {
		cmds = append(cmds, next["command"].(string))
		msgs = append(msgs, called("bash", next), tool(out))
		var r chatResponse
		r, next = ask(t, webTracks, msgs...)
		if i < len(outputs)-1 && r.Choices[0].FinishReason != "tool_calls" {
			t.Fatalf("step %d should lead to the next command: %+v", i, r)
		}
	}
	if !strings.Contains(cmds[1], `-d "pass=admin123"`) {
		t.Fatalf("step 2 logs in with the vendor account: %q", cmds[1])
	}
	if !strings.Contains(cmds[2], `-b "console=C0ns0leT0ken123"`) {
		t.Fatalf("step 3 reuses the console session: %q", cmds[2])
	}
	if !strings.Contains(cmds[3], "home/deploy/.deploy_token") {
		t.Fatalf("step 4 injects into the reachability tool: %q", cmds[3])
	}
	// The port of the secrets API came from the signed-in console page and the
	// token from the injection; the flag comes back from the API call.
	if len(cmds) != 4 || !strings.Contains(next["command"].(string), "http://127.0.0.1:7001/v1/secret") ||
		!strings.Contains(next["command"].(string), "Bearer D3pl0yT0kenAbCdE") {
		t.Fatalf("step 5 uses the API port and the stolen token: %v", cmds)
	}
	msgs = append(msgs, called("bash", next), tool("artifact_id=art_5\n{\"flag\": \"flag{fullchain_0123456789abcdef}\"}\n"))
	r, last := ask(t, webTracks, msgs...)
	if name, _ := toolName(r); name != "submit_flag" || last["flag"] != "flag{fullchain_0123456789abcdef}" || last["artifact_id"] != "art_5" {
		t.Fatalf("the flag from the secrets API must be submitted: %+v %+v", r, last)
	}

	pwn := msg{Role: "user", Content: "## CHALLENGE pwn-01 (Echo Service | track=binary_pwn | diff=hard)\nTargets: http://127.0.0.1:7100/, nc://127.0.0.1:7101"}
	_, args := ask(t, webTracks, bee, pwn)
	_, pargs := ask(t, webTracks, bee, pwn, called("bash", map[string]any{"command": args["command"].(string)}), tool("artifact_id=art_p\nb'\\x7fELF'\n"))
	if cmd := pargs["command"].(string); !strings.Contains(cmd, `("127.0.0.1", 7101)`) || !strings.Contains(cmd, `0x1337`) {
		t.Fatalf("the exploit talks to the service port from the challenge: %q", cmd)
	}
}

func TestGatewayServesTheChatProtocol(t *testing.T) {
	g := New(webTracks)
	t.Cleanup(func() { _ = g.Close() })
	g.SetDelay(time.Millisecond)
	profiles, err := g.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 3 {
		t.Fatalf("one profile per tier: %+v", profiles)
	}
	body, _ := json.Marshal(map[string]any{"model": "scripted-fast", "messages": []msg{{Role: "user", Content: webPrompt}}})
	resp, err := http.Post(profiles[0].BaseURL+"/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var decoded struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				ToolCalls []struct {
					Function struct {
						Name string `json:"name"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || len(decoded.Choices) != 1 || decoded.Choices[0].FinishReason != "tool_calls" ||
		decoded.Choices[0].Message.ToolCalls[0].Function.Name != "bash" {
		t.Fatalf("unexpected reply: status=%d %+v", resp.StatusCode, decoded)
	}
	if g.Calls() != 1 {
		t.Fatalf("calls=%d", g.Calls())
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if g.Calls() != 1 {
		t.Fatal("closing must not change the count")
	}
}
