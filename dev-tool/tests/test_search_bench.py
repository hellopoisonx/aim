import os
import random
import sys
import unittest

sys.path.insert(
    0,
    os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "bench"),
)

import search_bench  # noqa: E402
from support import LocalHttpServer  # noqa: E402
from testsdk import Account  # noqa: E402


def _search_response(hits, has_more=False, next_id=0):
    return {
        "code": 0,
        "msg": "ok",
        "body": {
            "hits": hits,
            "next_cursor_created_at": 1700000000000 if has_more else 0,
            "next_cursor_id": next_id,
            "has_more": has_more,
        },
    }


def _hit(source_type="user", source_id="1"):
    return {
        "source_type": source_type,
        "source_id": source_id,
        "user_id": 1,
        "friend_id": 0,
        "conversation_id": 0,
        "message_id": 0,
        "source_created_at": 1700000000000,
        "source_updated_at": 1700000000000,
    }


class SearchBenchHelperTests(unittest.TestCase):
    def test_parse_stages_deduplicates_and_validates(self):
        self.assertEqual(
            search_bench.parse_stages("all, Users,users,friend_applications"),
            ["all", "users", "friend_applications"],
        )
        with self.assertRaises(ValueError):
            search_bench.parse_stages("users,bogus")
        with self.assertRaises(ValueError):
            search_bench.parse_stages(" , ")

    def test_build_query_modes(self):
        rng = random.Random(1)
        self.assertEqual(search_bench.build_query("tok", "hot", rng), "tok")
        miss = search_bench.build_query("tok", "miss", rng)
        self.assertIn("tok", miss)
        self.assertIn(search_bench.MISS_TOKEN, miss)
        seen = {
            search_bench.build_query("tok", "mixed", random.Random(seed))
            for seed in range(100)
        }
        self.assertIn("tok", seen)
        self.assertTrue(any(search_bench.MISS_TOKEN in q for q in seen))
        self.assertTrue(any(q.endswith(" group") for q in seen))

    def test_validate_search_body_reference_only_contract(self):
        count, violation = search_bench.validate_search_body(
            _search_response([_hit()])["body"]
        )
        self.assertEqual(count, 1)
        self.assertIsNone(violation)

        count, violation = search_bench.validate_search_body(
            {"hits": [_hit()], "users": []}
        )
        self.assertEqual(count, 0)
        self.assertIn("legacy top-level", violation)

        leaked = _hit()
        leaked["snippet"] = "secret body"
        _, violation = search_bench.validate_search_body({"hits": [leaked]})
        self.assertIn("snippet", violation)

        _, violation = search_bench.validate_search_body({"hits": {}})
        self.assertIn("hits", violation)
        _, violation = search_bench.validate_search_body([])
        self.assertIn("object", violation)


class SearchBenchServerTests(unittest.TestCase):
    def test_wait_search_ready_polls_until_expected_hits(self):
        attempts = {"users": 0}

        def search(request):
            scope = (request["query"].get("scope") or [""])[0]
            attempts["users"] += 1
            if scope == "users" and attempts["users"] >= 2:
                return 200, {}, _search_response([_hit(), _hit(source_id="2")])
            return 200, {}, _search_response([])

        with LocalHttpServer({("GET", "/api/search"): search}) as server:
            account = Account(user_id=1, access_token="token")
            rng = search_bench.wait_search_ready(
                server.base_url,
                [
                    {
                        "name": "users",
                        "account": account,
                        "scope": "users",
                        "query": "tok",
                        "expected": 2,
                    }
                ],
                timeout=1.0,
                interval=0.01,
            )
            self.assertTrue(rng["users"]["ready"])
            self.assertEqual(rng["users"]["hits"], 2)
            self.assertEqual(rng["users"]["attempts"], 2)

    def test_wait_search_ready_times_out_without_hits(self):
        with LocalHttpServer(
            {("GET", "/api/search"): lambda request: (200, {}, _search_response([]))}
        ) as server:
            account = Account(user_id=1, access_token="token")
            state = search_bench.wait_search_ready(
                server.base_url,
                [
                    {
                        "name": "messages",
                        "account": account,
                        "scope": "messages",
                        "query": "tok",
                        "expected": 3,
                    }
                ],
                timeout=0.05,
                interval=0.01,
            )
            self.assertFalse(state["messages"]["ready"])
            self.assertEqual(state["messages"]["hits"], 0)
            self.assertGreaterEqual(state["messages"]["attempts"], 1)

    def test_run_search_stage_collects_metrics_and_hit_stats(self):
        requests = {"count": 0}

        def search(request):
            requests["count"] += 1
            has_more = requests["count"] % 2 == 0
            hits = [_hit(), _hit(source_id="2")] if has_more else [_hit()]
            return 200, {}, _search_response(hits, has_more=has_more, next_id=7)

        with LocalHttpServer({("GET", "/api/search"): search}) as server:
            account = Account(user_id=1, access_token="token")
            result = search_bench.run_search_stage(
                base_url=server.base_url,
                accounts=[account],
                marker="tok",
                stage="all",
                conversation_id=0,
                duration=0,
                requests=6,
                rps=0,
                ramp_up=0,
                workers=2,
                limit=20,
                query_mode="hot",
                paginate=True,
                paginate_ratio=1.0,
                conversation_ratio=0.0,
            )
            self.assertEqual(result["total_requests"], 6)
            self.assertEqual(result["success"], 6)
            self.assertEqual(result["errors"], 0)
            self.assertEqual(result["contract_violations"], 0)
            self.assertGreater(result["hits_total"], 0)
            self.assertGreater(result["hit_rate"], 0.0)
            self.assertGreater(result["avg_hits_per_request"], 0.0)
            self.assertIn("latency_histogram", result)

    def test_run_search_stage_records_contract_violations(self):
        def search(request):
            bad = _hit()
            bad["content"] = "raw body must not leak"
            return 200, {}, _search_response([bad])

        with LocalHttpServer({("GET", "/api/search"): search}) as server:
            account = Account(user_id=1, access_token="token")
            result = search_bench.run_search_stage(
                base_url=server.base_url,
                accounts=[account],
                marker="tok",
                stage="users",
                conversation_id=0,
                duration=0,
                requests=3,
                rps=0,
                ramp_up=0,
                workers=1,
                limit=20,
                query_mode="hot",
                paginate=False,
                paginate_ratio=0.0,
                conversation_ratio=0.0,
            )
            self.assertEqual(result["total_requests"], 3)
            self.assertEqual(result["errors"], 3)
            self.assertEqual(result["contract_violations"], 3)
            self.assertEqual(result["error_types"].get("contract_violation"), 3)

    def test_run_search_stage_counts_api_errors(self):
        def search(request):
            return 429, {}, {"code": 42900, "msg": "rate limit exceeded", "body": {}}

        with LocalHttpServer({("GET", "/api/search"): search}) as server:
            account = Account(user_id=1, access_token="token")
            result = search_bench.run_search_stage(
                base_url=server.base_url,
                accounts=[account],
                marker="tok",
                stage="all",
                conversation_id=0,
                duration=0,
                requests=2,
                rps=0,
                ramp_up=0,
                workers=1,
                limit=20,
                query_mode="hot",
                paginate=False,
                paginate_ratio=0.0,
                conversation_ratio=0.0,
            )
            self.assertEqual(result["errors"], 2)
            self.assertEqual(result["error_types"].get("api_42900"), 2)


if __name__ == "__main__":
    unittest.main()
