// Serves cachezip.vexlor.dev. The install scripts always come from the repository.
const RAW = "https://raw.githubusercontent.com/YashMahawa/cachezip/main";
export default {
  async fetch(request, env) {
    const { pathname } = new URL(request.url);
    if (pathname === "/install.sh" || pathname === "/install.ps1") return Response.redirect(RAW + pathname, 302);
    return env.ASSETS.fetch(request);
  },
};
