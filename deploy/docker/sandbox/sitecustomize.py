# 仅在带 EXPKIT_EXPORT_HOST 的 Expkit 规则容器内默认接受自签名证书 (兼容授权测试目标);
# 调用方显式传入 SSLContext 时按其配置执行, 工作空间沙箱保持默认校验.
import os
import ssl

if "EXPKIT_EXPORT_HOST" in os.environ:
    ssl._create_default_https_context = ssl._create_unverified_context

    _original_create_default_context = ssl.create_default_context

    def _create_default_context(*args, **kwargs):
        context = _original_create_default_context(*args, **kwargs)
        context.check_hostname = False
        context.verify_mode = ssl.CERT_NONE
        return context

    ssl.create_default_context = _create_default_context
