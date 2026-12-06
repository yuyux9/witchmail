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

const ensureDockerScript = `set -e
if ! command -v docker >/dev/null 2>&1; then
  echo "docker not found, installing..."
  if command -v apt-get >/dev/null 2>&1; then
    apt-get update
    apt-get install -y docker.io docker-compose-v2 || apt-get install -y docker.io docker-compose
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y docker docker-compose-plugin || dnf install -y docker docker-compose
  elif command -v yum >/dev/null 2>&1; then
    yum install -y docker docker-compose-plugin || yum install -y docker docker-compose
  elif command -v pacman >/dev/null 2>&1; then
    pacman -Sy --noconfirm docker docker-compose
  elif command -v curl >/dev/null 2>&1; then
    curl -fsSL https://get.docker.com | sh
  else
    echo "docker is not installed and no supported package manager was found" >&2
    exit 1
  fi
fi
command -v docker >/dev/null 2>&1 || { echo "docker install failed" >&2; exit 1; }

if ! docker compose version >/dev/null 2>&1 && ! command -v docker-compose >/dev/null 2>&1; then
  echo "docker compose not found, installing..."
  if command -v apt-get >/dev/null 2>&1; then
    apt-get install -y docker-compose-v2 || apt-get install -y docker-compose || true
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y docker-compose-plugin || true
  elif command -v yum >/dev/null 2>&1; then
    yum install -y docker-compose-plugin || true
  elif command -v pacman >/dev/null 2>&1; then
    pacman -Sy --noconfirm docker-compose || true
  fi
fi

if command -v systemctl >/dev/null 2>&1; then
  systemctl enable --now docker >/dev/null 2>&1 || true
fi

if docker compose version >/dev/null 2>&1; then
  echo "compose: v2"
elif command -v docker-compose >/dev/null 2>&1; then
  echo "compose: legacy"
else
  echo "docker compose is unavailable; install docker-compose-v2 or docker-compose" >&2
  exit 1
fi`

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

	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(ensureDockerScript)); err != nil {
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

	if err := step(ctx, r, j, sudoPrefix(t)+"bash -lc "+shellQuote(ensureDockerScript)); err != nil {
		return err
	}

	compose := fmt.Sprintf(`set -e
cd %[1]s
file=""
for f in compose.yml compose.yaml docker-compose.yml docker-compose.yaml; do
  if [ -f "$f" ]; then file="$f"; break; fi
done
if [ -z "$file" ]; then echo "no compose file found in $(pwd)" >&2; exit 1; fi
if docker compose version >/dev/null 2>&1; then DC="docker compose"; else DC="docker-compose"; fi
$DC -f "$file" up --build -d
$DC -f "$file" ps`, shellQuote(dir))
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
