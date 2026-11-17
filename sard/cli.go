//go:build linux

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const cliUsage = `sar — System Agent Runtime contract client (inside an Agent environment)

  sar status                         lifecycle state, tasks, graphical session
  sar gui start [--width W --height H] [--url URL]
  sar gui status | windows | stop
  sar gui open URL
  sar gui capture [--out FILE.png] [--window ID] [--max-side N]
  sar gui click X Y [--button N] [--count N]
  sar gui move X Y
  sar gui drag X Y TOX TOY
  sar gui scroll [X Y] --dy N [--dx N]
  sar gui key KEYS                   e.g. ctrl+l, Return, ctrl+shift+t
  sar gui type TEXT
  sar task start NAME [--rearm] [--key KEY] -- CMD...
  sar task list | logs ID [--tail N] | cancel ID
  sar call '{"op":"..."}'            raw contract request
Output is JSON. Exit status: 0 ok, 1 runtime condition (see "error"), 2 usage.`

func cliMain(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println(cliUsage)
		return 0
	}
	req, out, err := cliRequest(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sar:", err)
		return 2
	}
	res, err := cliCall(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sar:", err)
		return 1
	}
	if out != "" {
		if s, _ := res["pngB64"].(string); s != "" {
			b, _ := base64.StdEncoding.DecodeString(s)
			if err := os.WriteFile(out, b, 0644); err != nil {
				fmt.Fprintln(os.Stderr, "sar:", err)
				return 1
			}
			delete(res, "pngB64")
			res["file"] = out
		}
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	if ok, _ := res["ok"].(bool); !ok {
		return 1
	}
	return 0
}

func cliCall(req map[string]any) (map[string]any, error) {
	sock := os.Getenv("SAR_SOCK")
	if sock == "" {
		sock = "/run/sar/sar.sock"
	}
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("runtime socket: %v (are you inside an Agent environment?)", err)
	}
	defer c.Close()
	req["id"] = 1
	b, _ := json.Marshal(req)
	c.Write(append(b, '\n'))
	r := bufio.NewReaderSize(c, 1<<20)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var res map[string]any
	if err := json.Unmarshal(line, &res); err != nil {
		return nil, err
	}
	delete(res, "id")
	return res, nil
}

type flags struct {
	pos []string
	kv  map[string]string
	set map[string]bool
}

func parseFlags(args []string, valued ...string) flags {
	f := flags{kv: map[string]string{}, set: map[string]bool{}}
	isValued := map[string]bool{}
	for _, v := range valued {
		isValued[v] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			k := a[2:]
			if isValued[k] && i+1 < len(args) {
				f.kv[k] = args[i+1]
				i++
			} else {
				f.set[k] = true
			}
			continue
		}
		f.pos = append(f.pos, a)
	}
	return f
}

func num(s string) (float64, error) { return strconv.ParseFloat(s, 64) }

func cliRequest(args []string) (map[string]any, string, error) {
	need := func(f flags, n int) error {
		if len(f.pos) < n {
			return fmt.Errorf("missing arguments (see sar --help)")
		}
		return nil
	}
	nums := func(req map[string]any, names []string, vals []string) error {
		for i, n := range names {
			v, err := num(vals[i])
			if err != nil {
				return fmt.Errorf("%s must be a number", n)
			}
			req[n] = v
		}
		return nil
	}
	switch args[0] {
	case "status":
		return map[string]any{"op": "status"}, "", nil
	case "call":
		if len(args) < 2 {
			return nil, "", fmt.Errorf("call needs a JSON request")
		}
		var req map[string]any
		if err := json.Unmarshal([]byte(args[1]), &req); err != nil {
			return nil, "", err
		}
		return req, "", nil
	case "gui":
		if len(args) < 2 {
			return nil, "", fmt.Errorf("gui needs a subcommand")
		}
		sub := args[1]
		f := parseFlags(args[2:], "width", "height", "url", "out", "window", "max-side", "button", "count", "dy", "dx")
		switch sub {
		case "start":
			req := map[string]any{"op": "gui.start"}
			if f.kv["url"] != "" {
				req["url"] = f.kv["url"]
			}
			for _, k := range []string{"width", "height"} {
				if v := f.kv[k]; v != "" {
					n, err := num(v)
					if err != nil {
						return nil, "", err
					}
					req[k] = n
				}
			}
			return req, "", nil
		case "status":
			return map[string]any{"op": "gui.status"}, "", nil
		case "windows":
			return map[string]any{"op": "gui.windows"}, "", nil
		case "stop":
			return map[string]any{"op": "gui.stop"}, "", nil
		case "open":
			if err := need(f, 1); err != nil {
				return nil, "", err
			}
			return map[string]any{"op": "gui.open", "url": f.pos[0]}, "", nil
		case "capture":
			req := map[string]any{"op": "gui.capture"}
			if f.kv["window"] != "" {
				req["window"] = f.kv["window"]
			}
			if v := f.kv["max-side"]; v != "" {
				n, err := num(v)
				if err != nil {
					return nil, "", err
				}
				req["maxSide"] = n
			}
			return req, f.kv["out"], nil
		case "click", "move":
			if err := need(f, 2); err != nil {
				return nil, "", err
			}
			req := map[string]any{"op": "gui.input", "action": sub}
			if err := nums(req, []string{"x", "y"}, f.pos[:2]); err != nil {
				return nil, "", err
			}
			for _, k := range []string{"button", "count"} {
				if v := f.kv[k]; v != "" {
					n, err := num(v)
					if err != nil {
						return nil, "", err
					}
					req[k] = n
				}
			}
			return req, "", nil
		case "drag":
			if err := need(f, 4); err != nil {
				return nil, "", err
			}
			req := map[string]any{"op": "gui.input", "action": "drag"}
			if err := nums(req, []string{"x", "y", "toX", "toY"}, f.pos[:4]); err != nil {
				return nil, "", err
			}
			return req, "", nil
		case "scroll":
			req := map[string]any{"op": "gui.input", "action": "scroll"}
			if len(f.pos) >= 2 {
				if err := nums(req, []string{"x", "y"}, f.pos[:2]); err != nil {
					return nil, "", err
				}
			}
			for _, k := range []string{"dy", "dx"} {
				if v := f.kv[k]; v != "" {
					n, err := num(v)
					if err != nil {
						return nil, "", err
					}
					req[k] = n
				}
			}
			return req, "", nil
		case "key":
			if err := need(f, 1); err != nil {
				return nil, "", err
			}
			return map[string]any{"op": "gui.input", "action": "key", "keys": strings.Join(f.pos, " ")}, "", nil
		case "type":
			if len(args) < 3 {
				return nil, "", fmt.Errorf("type needs text")
			}
			return map[string]any{"op": "gui.input", "action": "type", "text": strings.Join(args[2:], " ")}, "", nil
		}
		return nil, "", fmt.Errorf("unknown gui subcommand %q", sub)
	case "task":
		if len(args) < 2 {
			return nil, "", fmt.Errorf("task needs a subcommand")
		}
		switch args[1] {
		case "list":
			return map[string]any{"op": "task.list"}, "", nil
		case "logs":
			f := parseFlags(args[2:], "tail")
			if err := need(f, 1); err != nil {
				return nil, "", err
			}
			req := map[string]any{"op": "task.logs", "taskId": f.pos[0]}
			if v := f.kv["tail"]; v != "" {
				n, _ := num(v)
				req["tail"] = n
			}
			return req, "", nil
		case "cancel":
			if len(args) < 3 {
				return nil, "", fmt.Errorf("cancel needs a task id")
			}
			return map[string]any{"op": "task.cancel", "taskId": args[2]}, "", nil
		case "start":
			sep := -1
			for i, a := range args {
				if a == "--" {
					sep = i
					break
				}
			}
			if sep < 0 || sep+1 >= len(args) {
				return nil, "", fmt.Errorf("task start NAME [--rearm] [--key K] -- CMD...")
			}
			f := parseFlags(args[2:sep], "key")
			req := map[string]any{"op": "task.start", "argv": toAny(args[sep+1:]), "recovery": "none"}
			if len(f.pos) > 0 {
				req["name"] = f.pos[0]
			}
			if f.set["rearm"] {
				req["recovery"] = "rearm"
			}
			if f.kv["key"] != "" {
				req["key"] = f.kv["key"]
			}
			return req, "", nil
		}
	}
	return nil, "", fmt.Errorf("unknown command %q (see sar --help)", args[0])
}

func toAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}
