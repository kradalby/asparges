module OverviewTest exposing (suite)

import Expect
import Fixture
import Page.Overview as Overview exposing (Msg(..))
import Test exposing (Test, describe, test)


step : Msg -> Overview.Model -> Overview.Model
step msg model =
    Overview.update msg model |> (\( m, _, _ ) -> m)


suite : Test
suite =
    describe "Overview"
        [ test "the delete question holds still while the delete is out" <|
            \_ ->
                Overview.init
                    |> Tuple.first
                    |> step (AskDelete (Fixture.event { id = 4, version = 1, summary = "" }))
                    |> step ConfirmDelete
                    |> step CancelDelete
                    |> .confirmDelete
                    |> Maybe.map .id
                    |> Expect.equal (Just 4)
        ]
