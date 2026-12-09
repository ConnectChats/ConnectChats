# ConnectChats self-hosted (selfhost/), built with the encryption core (go/) it seals with.
# Used by the deploy buttons in README.md (Render, Heroku, DigitalOcean) and by docker-compose.yml.
FROM golang:1.26-alpine@sha256:7092ef53ed1c692a612acc4547cd4f7779deff8936f5e12bd0da12e61fc06b95 AS build
WORKDIR /src
COPY go/go.mod go/go.sum go/
COPY selfhost/go.mod selfhost/go.sum selfhost/
RUN cd selfhost && go mod download
COPY go/ go/
COPY selfhost/ selfhost/
RUN cd selfhost && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/connectchats .

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/connectchats /connectchats
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/connectchats"]
