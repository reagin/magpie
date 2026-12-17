# magpie Makefile for deploying the gateway on a server with Docker
#
# The server needs only git and Docker: the image builds the admin page and
# the binary itself. Settings go in .env (cp .env.example .env).

COMPOSE := docker compose
# the images compose.yaml's service is built as (Compose labels them)
IMAGES  := label=com.docker.compose.service=magpie

.PHONY: help build deploy update logs stop clean env-check

# Default target
help:
	@echo "magpie Deployment Commands"
	@echo ""
	@echo "Build and deploy:"
	@echo "  make build                       - Build the image, leaving the running container as it is"
	@echo "  make deploy                      - Build the image and start the container, or recreate it"
	@echo "  make update                      - Pull this branch (fast-forward only) and deploy it"
	@echo ""
	@echo "Operate:"
	@echo "  make logs                        - Follow the container's logs"
	@echo "  make stop                        - Stop and remove the container, keeping the image and data"
	@echo ""
	@echo "Clean:"
	@echo "  make clean                       - Remove the container and its images, keeping the magpie-home volume"

# =============================================================================
# Build and deploy
# =============================================================================

# Build the magpie-gateway image without touching the running container
build: env-check
	$(COMPOSE) build

# Build the image and start the container; a changed image or .env recreates
# it, and the image it replaced is removed
deploy: env-check
	$(COMPOSE) up -d --build
	docker image prune -f --filter $(IMAGES)
	@$(COMPOSE) ps
	@port=$$(sed -n 's/^MAGPIE_PORT=//p' .env | tail -n 1); \
		host=$$(sed -n 's/^MAGPIE_HOST=//p' .env | tail -n 1 | tr -d '[]'); \
		case "$$host" in ""|0.0.0.0|::) host=localhost ;; *:*) host="[$$host]" ;; esac; \
		echo "✅ Deployed: the admin page is at http://$$host:$${port:-3000}/admin/"

# Pull this branch, then deploy it with the Makefile as pulled
update: env-check
	git pull --ff-only
	@$(MAKE) --no-print-directory deploy

# =============================================================================
# Operate
# =============================================================================

# Follow the container's logs from the last 200 lines
logs: env-check
	$(COMPOSE) logs -f --tail=200

# Stop the container after the requests in flight (MAGPIE_DRAIN) and remove
# it; the image stays for the next deploy, the magpie-home volume keeps the data
stop: env-check
	$(COMPOSE) down

# =============================================================================
# Clean
# =============================================================================

# Remove the container, its image and the old images earlier builds left;
# the magpie-home volume keeps the data
clean: env-check
	$(COMPOSE) down --rmi all
	docker image prune -f --filter $(IMAGES)
	@echo "✅ Cleaned"

# The deployment reads its settings from .env (compose.yaml)
env-check:
	@test -f .env || { echo "❌ .env not found: cp .env.example .env, then set MAGPIE_ADMIN_PASSWORD"; exit 1; }
