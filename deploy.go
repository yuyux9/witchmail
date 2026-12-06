package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
)

func base64Encode(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

func step(ctx context.Context, r Runner, j *Job, cmd string) error {
	j.log("$ " + cmd)
	err := r.RunStream(ctx, cmd, j.log)
	if err != nil {
		j.log("[exit] " + err.Error())
	}
	return err
}

func deployPackmate(ctx context.Context, r Runner, t Target, req deployRequest, j *Job) error {
	dir := req.Dir
	if dir == "" {
		dir = "/opt/packmate"
	}
	branch := "master"
	variant := "classic"
	if req.Variant == "spider" {
		branch = "packmate-spider"
		variant = "spider"
	}

	j.log(fmt.Sprintf("== Packmate (%s UI) -> %s", variant, dir))

	clone := fmt.Sprintf(`set -e
if [ -d %[1]s/.git ]; then
  cd %[1]s
  git fetch --all
  git checkout %[2]s
  git pull --ff-only
  git submodule update --init --recursive
else
  mkdir -p %[3]s
  git clone --recurse-submodules --branch %[2]s https://gitlab.com/yuyux9/Packmate.git %[1]s
fi`, shellQuote(dir), branch, shellQuote(dir+"/.."))
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(clone)); err != nil {
		return err
	}

	image := "eva13/packmate:latest"
	if variant == "spider" {
		image = "eva13/packmate:spider"
	}
	webPort := req.WebPort
	if webPort == 0 {
		webPort = 65000
	}
	if req.UsePrebuilt && webPort != 65000 {
		j.log("! prebuilt image always listens on 65000; the custom port is ignored")
	}
	if !req.UsePrebuilt {
		sed := fmt.Sprintf(`cd %s && sed -i -E "s/--server\.port=[0-9]+/--server.port=%d/" docker/Dockerfile_app`, shellQuote(dir), webPort)
		if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(sed)); err != nil {
			return err
		}
	}

	env := fmt.Sprintf(`PACKMATE_LOCAL_IP=%s
PACKMATE_WEB_LOGIN=%s
PACKMATE_WEB_PASSWORD=%s
PACKMATE_MODE=LIVE
PACKMATE_OLD_STREAMS_CLEANUP_ENABLED=true
PACKMATE_OLD_STREAMS_CLEANUP_INTERVAL=5
PACKMATE_OLD_STREAMS_CLEANUP_THRESHOLD=240
PACKMATE_DB_PASSWORD=%s
PACKMATE_INTERFACE=%s
PACKMATE_IMAGE=%s
`,
		req.LocalIP, req.Login, req.Password, randomToken(24), req.Interface, image)
	if err := writeFile(ctx, r, t, dir+"/.env", []byte(env), j); err != nil {
		return err
	}

	ensureDocker := `set -e
if ! command -v docker >/dev/null 2>&1; then
  if command -v apt-get >/dev/null 2>&1; then
    apt-get update
    apt-get install -y docker.io docker-compose-v2 || apt-get install -y docker.io docker-compose
  else
    echo "docker is not installed and apt-get is unavailable"; exit 1
  fi
fi
if docker compose version >/dev/null 2>&1; then echo "compose: v2"; else echo "compose: legacy"; fi`
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(ensureDocker)); err != nil {
		return err
	}

	compose := `set -e
cd %s
if docker compose version >/dev/null 2>&1; then DC="docker compose"; else DC="docker-compose -f docker-compose.yml"; fi
%s
$DC up -d
$DC ps`
	action := `$DC up -d --build`
	if req.UsePrebuilt {
		action = `$DC pull packmate || true
$DC up -d`
	}
	compose = fmt.Sprintf(compose, shellQuote(dir), action)
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(compose)); err != nil {
		return err
	}

	j.log(fmt.Sprintf("Packmate is up: http://%s:%d (UI: %s)", t.Host, webPort, variant))
	return nil
}

func deployFarm(ctx context.Context, r Runner, t Target, req deployRequest, j *Job) error {
	dir := req.Dir
	if dir == "" {
		dir = "/opt/CulhwchFarm"
	}
	password := req.FarmPass
	if password == "" {
		password = randomToken(12)
	}
	if strings.ContainsAny(password, "'\"") {
		return fmt.Errorf("password must not contain quotes")
	}

	j.log("== CulhwchFarm -> " + dir)
	clone := fmt.Sprintf(`set -e
if [ -d %[1]s/.git ]; then cd %[1]s; git fetch --all; git pull --ff-only; else mkdir -p %[2]s; git clone https://github.com/arkiix/CulhwchFarm.git %[1]s; fi`,
		shellQuote(dir), shellQuote(dir+"/.."))
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(clone)); err != nil {
		return err
	}

	sed := fmt.Sprintf(`set -e
cd %s
sed -i -E "s/^([[:space:]]*SERVER_PASSWORD:).*/\1 '%s'/" compose.yml
grep -n "SERVER_PASSWORD" compose.yml`, shellQuote(dir), password)
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(sed)); err != nil {
		return err
	}

	compose := fmt.Sprintf(`set -e
cd %s
if docker compose version >/dev/null 2>&1; then DC="docker compose"; else DC="docker-compose -f compose.yml"; fi
$DC up --build -d
$DC ps`, shellQuote(dir))
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(compose)); err != nil {
		return err
	}

	j.log("Farm is up: http://" + t.Host + ":8893 (password: " + password + ")")
	return nil
}

func deployFoxy(ctx context.Context, r Runner, t Target, req deployRequest, j *Job) error {
	dir := req.Dir
	if dir == "" {
		dir = "/opt/foxy"
	}
	j.log("== Foxy -> " + dir)
	clone := fmt.Sprintf(`set -e
if [ -d %[1]s/.git ]; then cd %[1]s; git fetch --all; git pull --ff-only; else mkdir -p %[2]s; git clone https://github.com/yuyux9/foxy.git %[1]s; fi`, shellQuote(dir), shellQuote(dir+"/.."))
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(clone)); err != nil {
		return err
	}

	deps := `set -e
if command -v apt-get >/dev/null 2>&1; then
  apt-get install -y curl netcat-openbsd git || true
fi
echo "foxy is installed at ` + dir + `"`
	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(deps)); err != nil {
		return err
	}
	j.log("Foxy ready. Run it on the box: cd " + dir + " && ./foxy.sh")
	return nil
}
