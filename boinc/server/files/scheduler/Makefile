# SPDX-License-Identifier: Apache-2.0
#
# The project's scheduler, BOINC's `cgi` (sched/Makefile.am: cgi_SOURCES = $(cgi_sources)), with our patched
# sched_check.cpp in place of the stock one (boinc/server/README.md, "The scheduler patch"). Built in the
# makeproject image against its BOINC build tree, the tree the stock cgi and the daemons come from (lib/, db/ and
# sched/ built, svn_version.h generated), and linked as the pilot validator is (boinc/validator/Makefile):
#
#   make -f Makefile BOINC=/usr/local/boinc SRC=<dir with our sched_check.cpp> check-sources cgi
#
# Objects and cgi land in the current directory. check-sources fails when the release's cgi_sources is no longer
# the list below (a BOINC bump): read the new list, update CGI_SOURCES, and rebuild.

BOINC ?=
SRC ?=
CXX ?= g++
CXXFLAGS ?= -g -O2
MYSQL_CONFIG ?= mysql_config

# cgi_sources in sched/Makefile.am at server 1.6.3 (351ad42a1), in its order.
CGI_SOURCES = buda.cpp credit.cpp edf_sim.cpp handle_request.cpp hr.cpp hr_info.cpp plan_class_spec.cpp \
	sched_array.cpp sched_assign.cpp sched_check.cpp sched_customize.cpp sched_files.cpp sched_host.cpp \
	sched_hr.cpp sched_keyword.cpp sched_limit.cpp sched_locality.cpp sched_main.cpp sched_nci.cpp \
	sched_resend.cpp sched_result.cpp sched_score.cpp sched_send.cpp sched_timezone.cpp ../vda/sched_vda.cpp \
	sched_version.cpp sched_types.cpp time_stats_log.cpp

# Makefile.incl's AM_CPPFLAGS and sched/Makefile.am's MYSQL_CFLAGS and PTHREAD_CFLAGS; automake adds -DHAVE_CONFIG_H.
CPPFLAGS = -DHAVE_CONFIG_H -I$(BOINC) -I$(BOINC)/api -I$(BOINC)/db -I$(BOINC)/lib -I$(BOINC)/lib/mac \
	-I$(BOINC)/sched -I$(BOINC)/tools -I$(BOINC)/vda $(shell $(MYSQL_CONFIG) --cflags) -pthread
# SCHED_DEPS: libsched, libboinc_crypt, libboinc (static, as the stock cgi's -static links them), MySQL, SSL, crypto.
LIBS = $(BOINC)/sched/.libs/libsched.a $(BOINC)/lib/.libs/libboinc_crypt.a $(BOINC)/lib/.libs/libboinc.a \
	$(shell $(MYSQL_CONFIG) --libs) -lssl -lcrypto -lz -pthread

OBJS = $(notdir $(CGI_SOURCES:.cpp=.o))
# Our directory first: its sched_check.cpp wins over the stock one.
vpath %.cpp $(SRC) $(BOINC)/sched $(BOINC)/vda

cgi: $(OBJS) | boinc-tree
	$(CXX) $(CXXFLAGS) -o $@ $(OBJS) $(LIBS)

%.o: %.cpp | boinc-tree
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) -c -o $@ $<

# Ours, never the stock file (no vpath search).
sched_check.o: $(SRC)/sched_check.cpp | boinc-tree
	$(CXX) $(CPPFLAGS) $(CXXFLAGS) -c -o $@ $(SRC)/sched_check.cpp

check-sources:
	@got="$$(sed -n '/^cgi_sources = /,/^$$/p' $(BOINC)/sched/Makefile.am | tr -d '\\' | tr -s ' \t\n' ' ' \
		| sed -e 's/^cgi_sources = //' -e 's/ $$//')"; \
	test "$$got" = "$(strip $(CGI_SOURCES))" || { \
		echo "sched/Makefile.am's cgi_sources is not the list in this Makefile (a BOINC bump?): $$got" >&2; exit 1; }

boinc-tree:
	@test -n "$(BOINC)" -a -n "$(SRC)" -a -f "$(SRC)/sched_check.cpp" -a -f "$(BOINC)/sched/.libs/libsched.a" \
		-a -f "$(BOINC)/svn_version.h" || { echo "BOINC=<a built BOINC server tree> SRC=<our sched_check.cpp's directory> are needed" >&2; exit 1; }

.PHONY: check-sources boinc-tree
