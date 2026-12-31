import ssl

ssl._create_default_https_context = ssl._create_unverified_context
_create_default_context = ssl.create_default_context


def _create_unchecked_context(*args, **kwargs):
    context = _create_default_context(*args, **kwargs)
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE
    return context


ssl.create_default_context = _create_unchecked_context
