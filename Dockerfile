FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /witchmail .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /witchmail /usr/local/bin/witchmail
VOLUME ["/data"]
EXPOSE 7777
ENTRYPOINT ["witchmail", "-listen", "0.0.0.0:7777", "-data", "/data"]
