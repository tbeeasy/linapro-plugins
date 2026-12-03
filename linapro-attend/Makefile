# LinaPro 插件 Makefile。
# 通用的代码生成目标（ctrl / dao）由仓库根目录的共享片段提供。

PLUGIN_ROOT := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))
REPO_ROOT := $(abspath $(PLUGIN_ROOT)/../../..)

include $(REPO_ROOT)/hack/makefiles/plugin.codegen.mk
