package main

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type PortInfo struct {
	Port int    `json:"port"`
	Type string `json:"type"`
	Code string `json:"code"`
}

type ServiceInfo struct {
	Dir     string     `json:"dir"`
	Name    string     `json:"name"`
	Compose string     `json:"compose"`
	Ports   []PortInfo `json:"ports"`
}

func scanServices(ctx context.Context, r Runner, dir string, j *Job) ([]ServiceInfo, error) {
	if dir == "" {
		dir = "/opt"
	}
	j.log("== scanning services in " + dir)

	find := fmt.Sprintf(`find %s -maxdepth 4 -type f \( -name docker-compose.yml -o -name docker-compose.yaml -o -name compose.yml -o -name compose.yaml \) -print 2>/dev/null | sort`, shellQuote(dir))
	out, err := r.RunBytes(ctx, find)
	if err != nil {
		return nil, err
	}
	files := strings.Split(strings.TrimSpace(string(out)), "\n")

	services := make([]ServiceInfo, 0)
	seenPorts := map[int]bool{}

	for _, file := range files {
		file = strings.TrimSpace(file)
		if file == "" {
			continue
		}
		data, err := r.RunBytes(ctx, "cat "+shellQuote(file))
		if err != nil {
			j.log("! cannot read " + file + ": " + err.Error())
			continue
		}
		ports := portsFromCompose(data)
		svc := ServiceInfo{
			Dir:     path.Dir(file),
			Name:    path.Base(path.Dir(file)),
			Compose: path.Base(file),
			Ports:   []PortInfo{},
		}
		for _, p := range ports {
			seenPorts[p] = true
			svc.Ports = append(svc.Ports, PortInfo{Port: p})
		}
		services = append(services, svc)
	}

	allPorts := make([]int, 0, len(seenPorts))
	for p := range seenPorts {
		allPorts = append(allPorts, p)
	}
	sort.Ints(allPorts)

	if len(allPorts) > 0 {
		var script strings.Builder
		script.WriteString("set +e\n")
		for _, p := range allPorts {
			fmt.Fprintf(&script, `if timeout 2 bash -c "echo >/dev/tcp/127.0.0.1/%d" 2>/dev/null; then
  code=$(curl -s -o /dev/null -m 2 -w '%%{http_code}' http://127.0.0.1:%d 2>/dev/null || true)
  echo "PORT %d ${code:-000}"
else
  echo "PORT %d closed"
fi
`, p, p, p, p)
		}
		j.log("== probing host ports via 127.0.0.1")
		probeOut, err := r.RunBytes(ctx, "bash -lc "+shellQuote(script.String()))
		if err != nil {
			j.log("! probe failed: " + err.Error())
		}
		status := map[int]PortInfo{}
		for _, line := range strings.Split(string(probeOut), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 || fields[0] != "PORT" {
				continue
			}
			port, _ := strconv.Atoi(fields[1])
			code := fields[2]
			status[port] = PortInfo{Port: port, Code: code}
		}
		for si := range services {
			for pi := range services[si].Ports {
				p := services[si].Ports[pi].Port
				st, ok := status[p]
				if !ok {
					continue
				}
				services[si].Ports[pi].Code = st.Code
				switch {
				case st.Code == "closed":
					services[si].Ports[pi].Type = "closed"
				case isHTTPCode(st.Code):
					services[si].Ports[pi].Type = "web"
				default:
					services[si].Ports[pi].Type = "non-web"
				}
			}
		}
	}

	for _, s := range services {
		ports := make([]string, 0, len(s.Ports))
		for _, p := range s.Ports {
			ports = append(ports, fmt.Sprintf("%d/%s", p.Port, p.Type))
		}
		j.log(fmt.Sprintf("  %-28s %-20s %s", s.Name, s.Compose, strings.Join(ports, ", ")))
	}
	j.log(fmt.Sprintf("== %d compose file(s), %d port(s)", len(services), len(allPorts)))
	return services, nil
}

func isHTTPCode(code string) bool {
	if len(code) != 3 {
		return false
	}
	return code[0] >= '1' && code[0] <= '5'
}

func portsFromCompose(data []byte) []int {
	var doc map[string]interface{}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	services, _ := doc["services"].(map[string]interface{})
	if services == nil {
		return nil
	}
	found := map[int]bool{}
	for _, rawService := range services {
		svc, _ := rawService.(map[string]interface{})
		if svc == nil {
			continue
		}
		ports, _ := svc["ports"].([]interface{})
		for _, rawPort := range ports {
			switch v := rawPort.(type) {
			case int:
				found[v] = true
			case string:
				if p := hostPortFromString(v); p > 0 {
					found[p] = true
				}
			case map[string]interface{}:
				if p := portFromMap(v); p > 0 {
					found[p] = true
				}
			}
		}
	}
	out := make([]int, 0, len(found))
	for p := range found {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

func hostPortFromString(s string) int {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "/"); i > 0 {
		s = s[:i]
	}
	if !strings.Contains(s, ":") {
		p, _ := strconv.Atoi(s)
		return p
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return 0
	}
	p, _ := strconv.Atoi(parts[len(parts)-2])
	return p
}

func portFromMap(m map[string]interface{}) int {
	if published, ok := m["published"]; ok {
		switch v := published.(type) {
		case int:
			return v
		case string:
			p, _ := strconv.Atoi(v)
			return p
		}
	}
	return 0
}

func archiveServices(ctx context.Context, r Runner, dir, downloads string, j *Job) (string, error) {
	if dir == "" {
		dir = "/opt"
	}
	name := "services_backup_" + time.Now().Format("20060102_150405") + ".tar.gz"
	tmp := "/tmp/" + name
	local := path.Join(downloads, name)

	j.log("== archiving " + dir)
	cmd := fmt.Sprintf("set -e; tar -czf %s -C %s .; ls -l %s", shellQuote(tmp), shellQuote(dir), shellQuote(tmp))
	if err := r.RunStream(ctx, cmd, j.log); err != nil {
		return "", err
	}
	if err := r.RunToFile(ctx, "cat "+shellQuote(tmp)+"; rm -f "+shellQuote(tmp), local); err != nil {
		return "", err
	}
	j.log("== archive saved: " + name)
	return name, nil
}
