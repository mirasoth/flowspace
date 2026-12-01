# flowspace-web image: serves the reference UI as static files via nginx.
#
# The web/ directory is a build-less SPA (plain HTML/JS/CSS). index.html
# references assets with root-absolute /assets/... URLs, so the entire
# web/ directory must be the nginx document root.
#
# Build context is the repository root (so web/ is at ./web/):
#   docker build -t flowspace-web:local -f web/Dockerfile .
FROM nginx:1.27-alpine
COPY web/ /usr/share/nginx/html/
EXPOSE 80
