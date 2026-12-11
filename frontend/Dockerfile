# Frontend image for Method B: nginx + the built React UI in ONE image.
# Stage 1 (node) compiles the UI; stage 2 (nginx) packages it.
# The nginx config is templated: MAGNETBOX_API is rendered in
# at container start (docker-entrypoint.d/40-render-backend.sh), so the same
# image can front ANY backend - the one in this compose file, or one elsewhere.
FROM node:22-alpine AS build
WORKDIR /app
# Dependencies first: package*.json only, so a source edit does not invalidate
# the npm layer. Rebuilding the UI on the ARM box then skips the slow install.
COPY web/package.json web/package-lock.json ./web/
RUN npm ci --prefix web
# Source after: a stale node_modules in the build context is ignored by
# .dockerignore, so the fresh install from the layer above stays intact.
COPY web/ ./web/
RUN npm run build --prefix web

FROM nginx:alpine
COPY --from=build /app/internal/webui/dist/ /usr/share/nginx/html/
COPY nginx.conf.template /etc/nginx/nginx.conf.template
COPY docker-entrypoint.d/40-render-backend.sh /docker-entrypoint.d/40-render-backend.sh
# uploaded files may carry Windows CRLF line endings: strip them (a \r in the
# shebang makes the entrypoint fail with "not found") and make the script executable
RUN sed -i 's/\r$//' /etc/nginx/nginx.conf.template /docker-entrypoint.d/40-render-backend.sh \
    && chmod +x /docker-entrypoint.d/40-render-backend.sh
# Ensure nginx (non-root user) can read all static assets
RUN chmod -R a+rX /usr/share/nginx/html/
