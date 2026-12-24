# Managed by makego. DO NOT EDIT.

# Must be set
$(call _assert_var,MAKEGO)
$(call _conditional_include,$(MAKEGO)/base.mk)
$(call _assert_var,UNAME_OS)
$(call _assert_var,UNAME_ARCH)
$(call _assert_var,CACHE_VERSIONS)
$(call _assert_var,CACHE_BIN)

# Settable
# https://github.com/mikefarah/yq/releases 20261109 checked 20261210
YQ_VERSION ?= v4.54.3

ifeq ($(UNAME_OS),Darwin)
YQ_OS := darwin
else ifeq ($(UNAME_OS),Linux)
YQ_OS := linux
endif

ifeq ($(UNAME_ARCH),x86_64)
YQ_ARCH := amd64
else ifeq ($(UNAME_ARCH),arm64)
YQ_ARCH := arm64
else ifeq ($(UNAME_ARCH),aarch64)
YQ_ARCH := arm64
else
YQ_ARCH := $(UNAME_ARCH)
endif


YQ := $(CACHE_BIN)/yq

$(CACHE_VERSIONS)/yq/yq-$(YQ_VERSION):
	@rm -f $(YQ)
	@rm -rf $(dir $@)
	@mkdir -p $(dir $@)
	$(eval YQ_TMP := $(shell mktemp -d))
	$(call _assert_var,YQ_TMP)
	curl -fsSL -o $(YQ_TMP)/yq \
		https://github.com/mikefarah/yq/releases/download/$(YQ_VERSION)/yq_$(YQ_OS)_$(YQ_ARCH)
	mv $(YQ_TMP)/yq $@
	@rm -rf $(YQ_TMP)
	@chmod +x $@
	@test -x $@
	@touch $@

$(YQ): $(CACHE_VERSIONS)/yq/yq-$(YQ_VERSION)
	@mkdir -p $(dir $@)
	@ln -sf $< $@
