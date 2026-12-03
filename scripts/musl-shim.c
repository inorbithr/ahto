/* Four glibc-only functions that DuckDB's prebuilt static libraries (go.duckdb.org/libduckdb)
 * call, so the binary links statically against musl (AHTO_STATIC=1 in scripts/build.sh,
 * atlas/adr/0008). malloc_trim only returns freed memory to the system and backtrace only
 * decorates a crash report, so both do nothing here; __res_init is musl's res_init. */
#include <resolv.h>
#include <stddef.h>

int malloc_trim(size_t pad) {
	(void)pad;
	return 0;
}

int backtrace(void **buf, int size) {
	(void)buf;
	(void)size;
	return 0;
}

char **backtrace_symbols(void *const *buf, int size) {
	(void)buf;
	(void)size;
	return NULL;
}

int __res_init(void) { return res_init(); }
