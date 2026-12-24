# Managed by makego. DO NOT EDIT.

# Must be set
$(call _assert_var,MAKEGO)
$(call _conditional_include,$(MAKEGO)/base.mk)
$(call _conditional_include,$(MAKEGO)/dep_buf.mk)
$(call _assert_var,CACHE_VERSIONS)
$(call _assert_var,CACHE_BIN)
$(call _assert_var,BUF_VERSION)

# We want to ensure we rebuild godoclint every time we require a new Go minor version.
# Otherwise, the cached version may not support the latest language features.
# This version is the go toolchain version (which may be more specific than the module
# version) to ensure the build handles specific language features in newer toolchains.
GODOCLINT_GOTOOLCHAIN_VERSION := $(patsubst go%,%,$(shell go env GOVERSION))
GODOCLINT_GO_VERSION := $(call _major_minor,$(GODOCLINT_GOTOOLCHAIN_VERSION))

# Settable
#
# Based off of dev branch.
# https://github.com/bufbuild/godoc-lint/commits/dev
GODOCLINT_VERSION ?= bdfc56fd22a090ecd78d0f6c957b3ee581d0dd31

GODOCLINT := $(CACHE_BIN)/godoclint

$(CACHE_VERSIONS)/godoclint/godoclint-$(GODOCLINT_VERSION)-go$(GODOCLINT_GO_VERSION):
	@rm -f $(GODOCLINT)
	@rm -rf $(dir $@)
	@mkdir -p $(dir $@)
	$(eval GODOCLINT_TMP := $(shell mktemp -d))
	$(call _assert_var,GODOCLINT_TMP)
	cd $(GODOCLINT_TMP) && \
		git clone https://github.com/bufbuild/godoc-lint && \
		cd ./godoc-lint && \
		git checkout $(GODOCLINT_VERSION) && \
		GOBIN=$(dir $@) GOTOOLCHAIN=go$(GODOCLINT_GOTOOLCHAIN_VERSION) go install ./cmd/godoclint
	@rm -rf $(GODOCLINT_TMP)
	@mv $(dir $@)/godoclint $@
	@test -x $@
	@touch $@

$(GODOCLINT): $(CACHE_VERSIONS)/godoclint/godoclint-$(GODOCLINT_VERSION)-go$(GODOCLINT_GO_VERSION)
	@mkdir -p $(dir $@)
	@ln -sf $< $@

dockerdeps:: $(GODOCLINT)
