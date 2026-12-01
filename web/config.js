/* Optional runtime configuration for the flowspace reference UI.
 *
 * This is a show-case client, NOT part of the API contract. Point it at the
 * /v1 root of any flowspace deployment by editing the assignment below, e.g.:
 *
 *   window.FLOWSPACE_API_BASE = 'http://127.0.0.1:8620/v1';
 *   window.FLOWSPACE_API_BASE = 'https://example.com/v1/flowspace/v1';
 *
 * The second form is for a server mounted under FLOWSPACE_BASE_PATH. When the
 * origin differs from the page origin, add this page's origin to the server's
 * FLOWSPACE_CORS_ALLOWED_ORIGINS (comma-separated allowlist).
 *
 * Leave it empty to fall back to <body data-api-base>, then to '/v1'.
 */
window.FLOWSPACE_API_BASE = '';
